package audit_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func seqsOf(items []audit.StoredEntry) []int64 {
	out := make([]int64, len(items))
	for i, it := range items {
		out[i] = it.Seq
	}
	return out
}

// T-09-03-1
// FR-071 AC1
func TestAuditLog_QueryFilters(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t)
	log := audit.NewLog(db.DB, audit.WithClock(clk), audit.WithRegistry(obs.NewSecretRegistry()))

	// Seed 10 entries for principal P across 2 accounts, 3 actions, 2 op_ids, times T0..T0+9m.
	specs := []struct {
		target string
		action string
		opID   string
	}{
		{"acc_1", audit.ActAccountConnect, ""},         // seq 1, T0+0m
		{"acc_1", audit.ActGateDecision, "op_1"},       // seq 2, T0+1m
		{"acc_1", audit.ActOpTransition, "op_1"},       // seq 3, T0+2m
		{"acc_2", audit.ActAccountConnect, ""},         // seq 4, T0+3m
		{"acc_2", audit.ActGateDecision, "op_2"},       // seq 5, T0+4m
		{"acc_2", audit.ActOpTransition, "op_2"},       // seq 6, T0+5m
		{"acc_1", audit.ActOpTransition, "op_1"},       // seq 7, T0+6m
		{"acc_2", audit.ActOpTransition, "op_2"},       // seq 8, T0+7m
		{"acc_1", audit.ActAccountDisconnect, ""},      // seq 9, T0+8m
		{"acc_2", audit.ActAccountDisconnect, ""},      // seq 10, T0+9m
	}
	for i, s := range specs {
		if _, err := log.Append(ctx, audit.Entry{
			At:          testkit.T0.Add(time.Duration(i) * time.Minute),
			PrincipalID: "pr_P",
			Actor:       "principal:pr_P",
			Action:      s.action,
			Target:      s.target,
			OpID:        s.opID,
			Detail:      map[string]any{"idx": i + 1},
		}); err != nil {
			t.Fatalf("Append #%d: %v", i+1, err)
		}
	}

	t2 := testkit.T0.Add(2 * time.Minute)
	t6 := testkit.T0.Add(6 * time.Minute)

	cases := []struct {
		name     string
		filter   audit.QueryFilter
		wantSeqs []int64
	}{
		{
			name:     "all_desc",
			filter:   audit.QueryFilter{PrincipalID: "pr_P"},
			wantSeqs: []int64{10, 9, 8, 7, 6, 5, 4, 3, 2, 1},
		},
		{
			name:     "from_to_inclusive",
			filter:   audit.QueryFilter{PrincipalID: "pr_P", Since: &t2, Until: &t6},
			wantSeqs: []int64{7, 6, 5, 4, 3},
		},
		{
			name:     "by_account",
			filter:   audit.QueryFilter{PrincipalID: "pr_P", Target: "acc_1"},
			wantSeqs: []int64{9, 7, 3, 2, 1},
		},
		{
			name:     "by_action",
			filter:   audit.QueryFilter{PrincipalID: "pr_P", Action: audit.ActOpTransition},
			wantSeqs: []int64{8, 7, 6, 3},
		},
		{
			name:     "by_op_id",
			filter:   audit.QueryFilter{PrincipalID: "pr_P", OpID: "op_2"},
			wantSeqs: []int64{8, 6, 5},
		},
		{
			name:     "account_and_action",
			filter:   audit.QueryFilter{PrincipalID: "pr_P", Target: "acc_2", Action: audit.ActOpTransition},
			wantSeqs: []int64{8, 6},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			page, err := audit.Query(ctx, db.DB, tc.filter)
			if err != nil {
				t.Fatalf("Query() = %v", err)
			}
			got := seqsOf(page.Items)
			if !slices.Equal(got, tc.wantSeqs) {
				t.Errorf("seqs = %v, want %v", got, tc.wantSeqs)
			}
		})
	}

	t.Run("cursor_pagination_limit_3", func(t *testing.T) {
		var all []int64
		cursor := ""
		pages := 0
		for {
			page, err := log.Query(ctx, audit.QueryFilter{
				PrincipalID: "pr_P",
				Limit:       3,
				Cursor:      cursor,
			})
			if err != nil {
				t.Fatalf("Query(page %d) = %v", pages, err)
			}
			pages++
			all = append(all, seqsOf(page.Items)...)
			if page.NextCursor == "" {
				break
			}
			cursor = page.NextCursor
			if pages > 10 {
				t.Fatal("pagination did not terminate")
			}
		}
		want := []int64{10, 9, 8, 7, 6, 5, 4, 3, 2, 1}
		if !slices.Equal(all, want) {
			t.Errorf("paginated seqs = %v, want %v", all, want)
		}
		if pages != 4 {
			t.Errorf("pages = %d, want 4 (3+3+3+1)", pages)
		}
	})
}

// T-09-03-2
// FR-071 AC1
// FR-019 AC1
func TestAuditLog_QueryPrincipalScoped(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t)
	log := audit.NewLog(db.DB, audit.WithClock(clk), audit.WithRegistry(obs.NewSecretRegistry()))

	for _, e := range []audit.Entry{
		{PrincipalID: "pr_P", Actor: "principal:pr_P", Action: audit.ActAccountConnect, Target: "acc_P", OpID: "op_P"},
		{PrincipalID: "pr_Q", Actor: "principal:pr_Q", Action: audit.ActAccountConnect, Target: "acc_Q", OpID: "op_Q"},
		{PrincipalID: "pr_P", Actor: "principal:pr_P", Action: audit.ActOpTransition, Target: "acc_P", OpID: "op_P"},
		{PrincipalID: "pr_Q", Actor: "principal:pr_Q", Action: audit.ActOpTransition, Target: "acc_Q", OpID: "op_Q"},
	} {
		if _, err := log.Append(ctx, e); err != nil {
			t.Fatalf("Append: %v", err)
		}
		clk.Advance(time.Second)
	}

	// P with no extra filters sees only P's rows.
	page, err := audit.Query(ctx, db.DB, audit.QueryFilter{PrincipalID: "pr_P"})
	if err != nil {
		t.Fatalf("Query(pr_P) = %v", err)
	}
	if len(page.Items) != 2 {
		t.Fatalf("len(items) = %d, want 2", len(page.Items))
	}
	for _, it := range page.Items {
		if it.PrincipalID != "pr_P" {
			t.Errorf("leaked entry for principal %q", it.PrincipalID)
		}
	}

	// P filtering by Q's op_id gets empty result.
	byOp, err := audit.Query(ctx, db.DB, audit.QueryFilter{PrincipalID: "pr_P", OpID: "op_Q"})
	if err != nil {
		t.Fatalf("Query(pr_P, op_Q) = %v", err)
	}
	if len(byOp.Items) != 0 {
		t.Errorf("Query(pr_P, op_Q) returned %d items, want 0", len(byOp.Items))
	}

	// P filtering by Q's account target gets empty result.
	byTarget, err := audit.Query(ctx, db.DB, audit.QueryFilter{PrincipalID: "pr_P", Target: "acc_Q"})
	if err != nil {
		t.Fatalf("Query(pr_P, acc_Q) = %v", err)
	}
	if len(byTarget.Items) != 0 {
		t.Errorf("Query(pr_P, acc_Q) returned %d items, want 0", len(byTarget.Items))
	}
}

// T-09-03-5
// T-09-03-6
// FR-071 AC1
func TestAuditLog_QueryValidationAndRedaction(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t)
	reg := obs.NewSecretRegistry()
	markers := testkit.MarkerSecrets()
	for _, s := range markers.All() {
		reg.Register(s)
	}
	log := audit.NewLog(db.DB, audit.WithClock(clk), audit.WithRegistry(reg))

	// Append an entry containing a marker secret; redaction happens at append time.
	if _, err := log.Append(ctx, audit.Entry{
		PrincipalID: "pr_P",
		Actor:       "principal:pr_P",
		Action:      audit.ActAccountConnect,
		Target:      "acc_1",
		Detail: map[string]any{
			"access_token": markers.MetaToken,
			"note":         "contains " + markers.AppSecret,
		},
	}); err != nil {
		t.Fatalf("Append: %v", err)
	}

	page, err := audit.Query(ctx, db.DB, audit.QueryFilter{PrincipalID: "pr_P"})
	if err != nil {
		t.Fatalf("Query() = %v", err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("len(items) = %d, want 1", len(page.Items))
	}
	raw, err := json.Marshal(page.Items[0].Detail)
	if err != nil {
		t.Fatalf("marshal detail: %v", err)
	}
	if !strings.Contains(string(raw), "[REDACTED]") {
		t.Errorf("detail = %s, want [REDACTED]", string(raw))
	}
	testkit.ScanForMarkers(t, "audit.Query detail", raw)

	// Validation errors.
	t1 := testkit.T0
	t2 := testkit.T0.Add(time.Minute)

	badCases := []struct {
		name      string
		filter    audit.QueryFilter
		wantField string
	}{
		{
			name:      "from_after_to",
			filter:    audit.QueryFilter{PrincipalID: "pr_P", Since: &t2, Until: &t1},
			wantField: "from",
		},
		{
			name:      "limit_negative",
			filter:    audit.QueryFilter{PrincipalID: "pr_P", Limit: -1},
			wantField: "limit",
		},
		{
			name:      "limit_above_max",
			filter:    audit.QueryFilter{PrincipalID: "pr_P", Limit: 201},
			wantField: "limit",
		},
		{
			name:      "malformed_cursor",
			filter:    audit.QueryFilter{PrincipalID: "pr_P", Cursor: "!!"},
			wantField: "cursor",
		},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := audit.Query(ctx, db.DB, tc.filter)
			e, ok := errs.As(err)
			if !ok || e.Code != errs.CodeInvalidArgument {
				t.Fatalf("Query(%s) = %v, want CodeInvalidArgument", tc.name, err)
			}
			if got := e.Details["field"]; got != tc.wantField {
				t.Errorf("details.field = %v, want %q", got, tc.wantField)
			}
		})
	}
}
