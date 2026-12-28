package store_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func newOp(id string, phase domain.Phase, updatedAt time.Time) domain.Operation {
	return domain.Operation{
		ID:            id,
		PrincipalID:   "pr_1",
		AccountID:     "acc_1",
		Kind:          "post",
		Phase:         phase,
		Version:       1,
		IntentJSON:    `{"text":"hello"}`,
		PayloadDigest: "sha256:abc",
		PreviewText:   "hello",
		CreatedAt:     testkit.T0,
		UpdatedAt:     updatedAt,
	}
}

func mustInsert(t *testing.T, db *testkit.DB, op domain.Operation) {
	t.Helper()
	if err := db.Operations().Insert(context.Background(), op); err != nil {
		t.Fatalf("Insert(%s) = %v", op.ID, err)
	}
}

func eventCount(t *testing.T, db *testkit.DB, opID string) int {
	t.Helper()
	var n int
	err := db.SQL().QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM operation_events WHERE op_id = ?`, opID).Scan(&n)
	if err != nil {
		t.Fatalf("counting events of %s: %v", opID, err)
	}
	return n
}

// T-01-08-4
// FR-007 AC3
func TestOperations_TransitionWrongFrom_ErrConflict(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t, store.WithClock(testkit.FixedClock(testkit.T0)))
	mustInsert(t, db, newOp("op_0001", domain.PREPARED, testkit.T0))

	err := db.Operations().Transition(ctx, "op_0001", domain.APPROVED, domain.CANCELLED, store.OpPatch{})
	if !errors.Is(err, store.ErrConflict) {
		t.Fatalf("Transition(from=APPROVED) on a PREPARED op = %v, want store.ErrConflict", err)
	}

	got, err := db.Operations().Get(ctx, "op_0001")
	if err != nil {
		t.Fatalf("Get() = %v", err)
	}
	if got.Phase != domain.PREPARED || got.Version != 1 || !got.UpdatedAt.Equal(testkit.T0) {
		t.Errorf("row changed after a conflicting Transition: phase=%q version=%d updated_at=%v", got.Phase, got.Version, got.UpdatedAt)
	}
	if n := eventCount(t, db, "op_0001"); n != 0 {
		t.Errorf("operation_events has %d rows after a conflicting Transition, want 0", n)
	}
}

// T-01-08-5
// FR-007 AC3
func TestOperations_TransitionBumpsVersionAndAppendsEvent(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	mustInsert(t, db, newOp("op_0001", domain.PREPARED, testkit.T0))

	clk.Advance(5 * time.Minute)
	approvedAt := testkit.T0.Add(5 * time.Minute)
	patch := store.OpPatch{ConfirmChannel: "tool_code", ApprovedBy: "pr_1", ApprovedAt: approvedAt}
	if err := db.Operations().Transition(ctx, "op_0001", domain.PREPARED, domain.APPROVED, patch); err != nil {
		t.Fatalf("Transition(PREPARED -> APPROVED) = %v", err)
	}

	got, err := db.Operations().Get(ctx, "op_0001")
	if err != nil {
		t.Fatalf("Get() = %v", err)
	}
	if got.Phase != domain.APPROVED {
		t.Errorf("phase = %q, want APPROVED", got.Phase)
	}
	if got.Version != 2 {
		t.Errorf("version = %d, want 2", got.Version)
	}
	if got.ConfirmChannel != "tool_code" || got.ApprovedBy != "pr_1" || !got.ApprovedAt.Equal(approvedAt) {
		t.Errorf("patch not stored: channel=%q approved_by=%q approved_at=%v", got.ConfirmChannel, got.ApprovedBy, got.ApprovedAt)
	}
	if !got.UpdatedAt.Equal(approvedAt) {
		t.Errorf("updated_at = %v, want the injected clock time %v", got.UpdatedAt, approvedAt)
	}
	// Fields outside the patch are left unchanged.
	if got.IntentJSON != `{"text":"hello"}` || got.PayloadDigest != "sha256:abc" || got.PrincipalID != "pr_1" {
		t.Errorf("unpatched fields changed: %+v", got)
	}

	rows, err := db.SQL().QueryContext(ctx, `SELECT from_phase, to_phase FROM operation_events WHERE op_id = ?`, "op_0001")
	if err != nil {
		t.Fatalf("reading events: %v", err)
	}
	defer rows.Close()
	type ev struct{ from, to string }
	var events []ev
	for rows.Next() {
		var e ev
		if err := rows.Scan(&e.from, &e.to); err != nil {
			t.Fatal(err)
		}
		events = append(events, e)
	}
	if len(events) != 1 || events[0] != (ev{"PREPARED", "APPROVED"}) {
		t.Fatalf("operation_events = %+v, want exactly one PREPARED -> APPROVED row", events)
	}
}

// T-01-08-6
// FR-007 AC3, FR-031 AC3
func TestOperations_ConcurrentTransition_ExactlyOneWins(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t, store.WithClock(testkit.FixedClock(testkit.T0)))
	mustInsert(t, db, newOp("op_0001", domain.PREPARED, testkit.T0))

	const writers = 8
	errs := make([]error, writers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs[i] = db.Operations().Transition(ctx, "op_0001", domain.PREPARED, domain.APPROVED, store.OpPatch{})
		}()
	}
	close(start)
	wg.Wait()

	var wins, conflicts int
	for i, err := range errs {
		switch {
		case err == nil:
			wins++
		case errors.Is(err, store.ErrConflict):
			conflicts++
		default:
			t.Errorf("writer %d: unexpected error %v (want nil or store.ErrConflict)", i, err)
		}
	}
	if wins != 1 || conflicts != writers-1 {
		t.Fatalf("got %d winners and %d conflicts, want 1 and %d", wins, conflicts, writers-1)
	}

	got, err := db.Operations().Get(ctx, "op_0001")
	if err != nil {
		t.Fatal(err)
	}
	if got.Phase != domain.APPROVED || got.Version != 2 {
		t.Errorf("final state phase=%q version=%d, want APPROVED / 2", got.Phase, got.Version)
	}
	if n := eventCount(t, db, "op_0001"); n != 1 {
		t.Errorf("operation_events has %d rows, want 1", n)
	}
}

// T-01-08-7
// FR-007 AC3
func TestOperations_FailedCommitLeavesRowUnchanged(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t, store.WithClock(testkit.FixedClock(testkit.T0)))
	mustInsert(t, db, newOp("op_0001", domain.PREPARED, testkit.T0))

	db.FailNextCommit()
	err := db.Operations().Transition(ctx, "op_0001", domain.PREPARED, domain.APPROVED, store.OpPatch{ApprovedBy: "pr_1"})
	if err == nil {
		t.Fatal("Transition() = nil with FailNextCommit set, want an error")
	}
	if errors.Is(err, store.ErrConflict) {
		t.Fatalf("Transition() = %v, a failed commit must not look like a CAS conflict", err)
	}

	got, getErr := db.Operations().Get(ctx, "op_0001")
	if getErr != nil {
		t.Fatalf("Get() = %v", getErr)
	}
	if got.Phase != domain.PREPARED || got.Version != 1 || got.ApprovedBy != "" {
		t.Errorf("row changed after a failed commit: phase=%q version=%d approved_by=%q", got.Phase, got.Version, got.ApprovedBy)
	}
	if n := eventCount(t, db, "op_0001"); n != 0 {
		t.Errorf("operation_events has %d rows after a failed commit, want 0", n)
	}
}

// T-01-08-8
// FR-007 AC3
func TestOperations_ListStuck_OlderThanCutoff(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t, store.WithClock(testkit.FixedClock(testkit.T0)))
	cutoff := testkit.T0.Add(15 * time.Minute)

	// IDs are deliberately not in updated_at order, so "ordered by id" is observable.
	mustInsert(t, db, newOp("op_0002", domain.PUBLISHING, testkit.T0))                     // older than cutoff
	mustInsert(t, db, newOp("op_0001", domain.PUBLISHING, testkit.T0.Add(10*time.Minute))) // older than cutoff
	mustInsert(t, db, newOp("op_0003", domain.PUBLISHING, testkit.T0.Add(20*time.Minute))) // newer than cutoff
	mustInsert(t, db, newOp("op_0004", domain.PUBLISHING, cutoff))                         // exactly at cutoff: not "before"
	mustInsert(t, db, newOp("op_0005", domain.PREPARED, testkit.T0))                       // old but another phase

	got, err := db.Operations().ListStuck(ctx, []domain.Phase{domain.PUBLISHING}, cutoff)
	if err != nil {
		t.Fatalf("ListStuck() = %v", err)
	}
	var ids []string
	for _, op := range got {
		ids = append(ids, op.ID)
		if op.Phase != domain.PUBLISHING {
			t.Errorf("%s has phase %q, want PUBLISHING", op.ID, op.Phase)
		}
	}
	want := []string{"op_0001", "op_0002"}
	if len(ids) != len(want) || ids[0] != want[0] || ids[1] != want[1] {
		t.Fatalf("ListStuck ids = %v, want %v", ids, want)
	}
}
