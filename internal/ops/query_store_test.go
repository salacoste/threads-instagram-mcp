package ops_test

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-05-08-1
// FR-032 AC1
func TestOpsQuery_GetPhaseEventsChannelLinks(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	svc := ops.New(db.DB, clk, testkit.SeqIDGen(), &releaseRecorder{})
	gate := confirm.NewGate(testGateKey())

	op, err := svc.Prepare(ctx, ops.PrepareInput{
		Principal: "p1",
		AccountID: "acct_a",
		Intent:    domain.PostIntent{Text: "Published post"},
		Preview:   "Published post",
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	clk.Advance(time.Minute)
	approval := approveViaGate(t, gate, op, clk.Now())
	if _, err := svc.Approve(ctx, approval); err != nil {
		t.Fatalf("Approve: %v", err)
	}

	clk.Advance(time.Minute)
	if err := db.Operations().Transition(ctx, op.ID, domain.APPROVED, domain.CONTAINER_CREATED, store.OpPatch{
		ContainerIDsJSON: `["c_1"]`,
	}); err != nil {
		t.Fatalf("Transition CONTAINER_CREATED: %v", err)
	}
	clk.Advance(time.Minute)
	if err := db.Operations().Transition(ctx, op.ID, domain.CONTAINER_CREATED, domain.CONTAINER_READY, store.OpPatch{}); err != nil {
		t.Fatalf("Transition CONTAINER_READY: %v", err)
	}
	clk.Advance(time.Minute)
	if err := db.Operations().Transition(ctx, op.ID, domain.CONTAINER_READY, domain.PUBLISHING, store.OpPatch{}); err != nil {
		t.Fatalf("Transition PUBLISHING: %v", err)
	}
	clk.Advance(time.Minute)
	if err := db.Operations().Transition(ctx, op.ID, domain.PUBLISHING, domain.PUBLISHED, store.OpPatch{
		MediaID:   "m_1",
		Permalink: "https://www.threads.com/@a/post/X",
	}); err != nil {
		t.Fatalf("Transition PUBLISHED: %v", err)
	}

	view, err := svc.Get(ctx, "p1", op.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if view.Phase != domain.PUBLISHED {
		t.Errorf("Phase = %q, want PUBLISHED", view.Phase)
	}
	if view.ConfirmChannel != string(confirm.ChannelMRTR) {
		t.Errorf("ConfirmChannel = %q, want mrtr", view.ConfirmChannel)
	}
	if view.MediaID != "m_1" {
		t.Errorf("MediaID = %q, want m_1", view.MediaID)
	}
	if view.Permalink != "https://www.threads.com/@a/post/X" {
		t.Errorf("Permalink = %q, want https://www.threads.com/@a/post/X", view.Permalink)
	}
	if len(view.Events) != 6 {
		t.Fatalf("Events len = %d, want 6", len(view.Events))
	}
	if view.Events[0].From != "" || view.Events[0].To != "PREPARED" || view.Events[0].Actor != "agent" {
		t.Errorf("event[0] = %+v", view.Events[0])
	}
	if view.Events[1].From != "PREPARED" || view.Events[1].To != "APPROVED" || view.Events[1].Actor != "human:p1" {
		t.Errorf("event[1] = %+v", view.Events[1])
	}
	for i := 1; i < len(view.Events); i++ {
		if view.Events[i].At.Before(view.Events[i-1].At) {
			t.Errorf("events not in chronological order at index %d: %v < %v", i, view.Events[i].At, view.Events[i-1].At)
		}
	}

	// Ensure OpView JSON does not expose raw intent_json.
	b, err := json.Marshal(view)
	if err != nil {
		t.Fatalf("marshal OpView: %v", err)
	}
	if strings.Contains(string(b), "intent_json") {
		t.Errorf("OpView JSON must not expose intent_json: %s", b)
	}
}

// T-05-08-2
// FR-032 AC2
func TestOpsQuery_ListFiltersAndPaging(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	svc := ops.New(db.DB, clk, testkit.SeqIDGen(), &releaseRecorder{})
	gate := confirm.NewGate(testGateKey())

	// Seed 6 ops at T0+0..5m over 2 accounts (acct_a, acct_b) and 3 phases (PREPARED, APPROVED, CANCELLED).
	type seedSpec struct {
		account string
		phase   domain.Phase
	}
	specs := []seedSpec{
		{"acct_a", domain.PREPARED},  // op_0001 at T0+0m
		{"acct_b", domain.APPROVED},  // op_0002 at T0+1m
		{"acct_a", domain.CANCELLED}, // op_0003 at T0+2m
		{"acct_a", domain.PREPARED},  // op_0004 at T0+3m
		{"acct_b", domain.PREPARED},  // op_0005 at T0+4m
		{"acct_a", domain.APPROVED},  // op_0006 at T0+5m
	}

	for i, sp := range specs {
		clk.Set(testkit.T0.Add(time.Duration(i) * time.Minute))
		op, err := svc.Prepare(ctx, ops.PrepareInput{
			Principal: "p1",
			AccountID: sp.account,
			Intent:    domain.PostIntent{Text: "msg"},
			Preview:   "msg",
		})
		if err != nil {
			t.Fatalf("Prepare %d: %v", i, err)
		}
		if sp.phase == domain.APPROVED {
			a := approveViaGate(t, gate, op, clk.Now())
			if _, err := svc.Approve(ctx, a); err != nil {
				t.Fatalf("Approve %s: %v", op.ID, err)
			}
		}
		if sp.phase == domain.CANCELLED {
			if _, err := svc.Cancel(ctx, op.ID, ops.ActorAgent, "test"); err != nil {
				t.Fatalf("Cancel %s: %v", op.ID, err)
			}
		}
	}

	idsOf := func(page ops.ListPage) []string {
		out := make([]string, len(page.Items))
		for i, it := range page.Items {
			out[i] = it.OpID
		}
		return out
	}

	t.Run("all_empty_phases", func(t *testing.T) {
		page, err := svc.List(ctx, "p1", ops.ListFilter{})
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		want := []string{"op_0006", "op_0005", "op_0004", "op_0003", "op_0002", "op_0001"}
		if got := idsOf(page); !reflect.DeepEqual(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
		if page.NextCursor != "" {
			t.Errorf("NextCursor = %q, want empty", page.NextCursor)
		}
	})

	t.Run("phase_only", func(t *testing.T) {
		page, err := svc.List(ctx, "p1", ops.ListFilter{Phases: []domain.Phase{domain.PREPARED}})
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		want := []string{"op_0005", "op_0004", "op_0001"}
		if got := idsOf(page); !reflect.DeepEqual(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})

	t.Run("account_only", func(t *testing.T) {
		page, err := svc.List(ctx, "p1", ops.ListFilter{Account: "acct_b"})
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		want := []string{"op_0005", "op_0002"}
		if got := idsOf(page); !reflect.DeepEqual(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})

	t.Run("since_until", func(t *testing.T) {
		page, err := svc.List(ctx, "p1", ops.ListFilter{
			Since: testkit.T0.Add(time.Minute),
			Until: testkit.T0.Add(4 * time.Minute),
		})
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		want := []string{"op_0005", "op_0004", "op_0003", "op_0002"}
		if got := idsOf(page); !reflect.DeepEqual(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})

	t.Run("combined_phase_account_since_until", func(t *testing.T) {
		page, err := svc.List(ctx, "p1", ops.ListFilter{
			Phases:  []domain.Phase{domain.PREPARED},
			Account: "acct_a",
			Since:   testkit.T0.Add(time.Minute),
			Until:   testkit.T0.Add(5 * time.Minute),
		})
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		want := []string{"op_0004"}
		if got := idsOf(page); !reflect.DeepEqual(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})

	t.Run("cursor_paging_limit_2", func(t *testing.T) {
		var collected []string
		cursor := ""
		pages := 0
		for {
			page, err := svc.List(ctx, "p1", ops.ListFilter{Limit: 2, Cursor: cursor})
			if err != nil {
				t.Fatalf("List page %d: %v", pages, err)
			}
			pages++
			collected = append(collected, idsOf(page)...)
			if page.NextCursor == "" {
				break
			}
			cursor = page.NextCursor
			if pages > 10 {
				t.Fatal("pagination did not terminate")
			}
		}
		want := []string{"op_0006", "op_0005", "op_0004", "op_0003", "op_0002", "op_0001"}
		if !reflect.DeepEqual(collected, want) {
			t.Errorf("paged ids = %v, want %v", collected, want)
		}
		if pages != 3 {
			t.Errorf("pages = %d, want 3", pages)
		}
	})
}

// T-05-08-7
// FR-032 AC1
func TestOpsQuery_PrincipalIsolation(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	svc := ops.New(db.DB, clk, testkit.SeqIDGen(), &releaseRecorder{})

	opP1, err := svc.Prepare(ctx, ops.PrepareInput{
		Principal: "p1",
		AccountID: "acct_1",
		Intent:    domain.PostIntent{Text: "p1 secret post"},
		Preview:   "p1 secret post",
	})
	if err != nil {
		t.Fatalf("Prepare p1: %v", err)
	}
	opP2, err := svc.Prepare(ctx, ops.PrepareInput{
		Principal: "p2",
		AccountID: "acct_2",
		Intent:    domain.PostIntent{Text: "p2 post"},
		Preview:   "p2 post",
	})
	if err != nil {
		t.Fatalf("Prepare p2: %v", err)
	}

	// Foreign Get returns not_found identically to unknown op.
	_, errForeign := svc.Get(ctx, "p2", opP1.ID)
	_, errUnknown := svc.Get(ctx, "p2", "op_9999")
	ef, ok1 := errs.As(errForeign)
	eu, ok2 := errs.As(errUnknown)
	if !ok1 || ef.Code != errs.CodeNotFound || !ok2 || eu.Code != errs.CodeNotFound {
		t.Fatalf("expected not_found for foreign (%v) and unknown (%v)", errForeign, errUnknown)
	}

	// Foreign CancelForPrincipal returns not_found and leaves opP1 untouched.
	_, err = svc.CancelForPrincipal(ctx, "p2", opP1.ID, ops.ActorAgent, "hijack")
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeNotFound {
		t.Fatalf("CancelForPrincipal(foreign) = %v, want not_found", err)
	}
	stillP1, err := svc.Get(ctx, "p1", opP1.ID)
	if err != nil || stillP1.Phase != domain.PREPARED {
		t.Fatalf("opP1 modified by foreign cancel: view=%+v err=%v", stillP1, err)
	}

	// List only returns ops owned by the requesting principal.
	pageP2, err := svc.List(ctx, "p2", ops.ListFilter{})
	if err != nil {
		t.Fatalf("List(p2): %v", err)
	}
	if len(pageP2.Items) != 1 || pageP2.Items[0].OpID != opP2.ID {
		t.Errorf("List(p2) = %+v, want only %s", pageP2.Items, opP2.ID)
	}
}
