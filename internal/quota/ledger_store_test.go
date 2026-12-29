package quota_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func newTestLedger(t *testing.T) (*quota.Ledger, *testkit.DB, *testkit.Clock) {
	t.Helper()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	ids := testkit.SeqIDGen()
	return quota.NewLedger(db.DB, clk, ids, quota.DefaultLimits), db, clk
}

func seedCommittedPosts(t *testing.T, l *quota.Ledger, acct string, n int) {
	t.Helper()
	ctx := context.Background()
	for i := 0; i < n; i++ {
		id, err := l.Reserve(ctx, acct, domain.BucketPosts, fmt.Sprintf("seed_%s_%04d", acct, i))
		if err != nil {
			t.Fatalf("seed Reserve #%d: %v", i, err)
		}
		if err := l.Commit(ctx, id); err != nil {
			t.Fatalf("seed Commit #%d: %v", i, err)
		}
	}
}

func ledgerRowCount(t *testing.T, db *testkit.DB) int {
	t.Helper()
	var n int
	if err := db.SQL().QueryRowContext(context.Background(), `SELECT COUNT(*) FROM quota_ledger`).Scan(&n); err != nil {
		t.Fatalf("counting quota_ledger rows: %v", err)
	}
	return n
}

func ledgerStateForOp(t *testing.T, db *testkit.DB, opID string) string {
	t.Helper()
	var state string
	if err := db.SQL().QueryRowContext(context.Background(),
		`SELECT state FROM quota_ledger WHERE op_id = ?`, opID).Scan(&state); err != nil {
		t.Fatalf("reading state for op %s: %v", opID, err)
	}
	return state
}

func setupAllPhases(t *testing.T, l *quota.Ledger, db *testkit.DB) map[domain.Phase]string {
	t.Helper()
	ctx := context.Background()
	opIDs := make(map[domain.Phase]string, len(domain.AllPhases()))
	for i, phase := range domain.AllPhases() {
		opID := fmt.Sprintf("op_phase_%02d", i)
		op := domain.Operation{
			ID:          opID,
			PrincipalID: "pr_1",
			AccountID:   "acc_1",
			Kind:        string(domain.KindPost),
			Phase:       phase,
			Version:     1,
			CreatedAt:   testkit.T0,
			UpdatedAt:   testkit.T0,
		}
		if err := db.Operations().Insert(ctx, op); err != nil {
			t.Fatalf("Insert(%s, %s): %v", opID, phase, err)
		}
		if _, err := l.Reserve(ctx, "acc_1", domain.BucketPosts, opID); err != nil {
			t.Fatalf("Reserve(%s): %v", opID, err)
		}
		if err := l.ApplyPhase(ctx, opID, phase); err != nil {
			t.Fatalf("ApplyPhase(%s, %s): %v", opID, phase, err)
		}
		opIDs[phase] = opID
	}
	return opIDs
}

// T-08-01-2
// FR-060 AC1
func TestLedger_ReserveUntilFull_BucketFull(t *testing.T) {
	ctx := context.Background()
	l, db, clk := newTestLedger(t)

	// Oldest entry at T0; subsequent 248 entries at T0+1s so oldest.at is unambiguously T0.
	firstID, err := l.Reserve(ctx, "acc_1", domain.BucketPosts, "seed_0000")
	if err != nil {
		t.Fatalf("first Reserve: %v", err)
	}
	if err := l.Commit(ctx, firstID); err != nil {
		t.Fatalf("first Commit: %v", err)
	}
	clk.Advance(time.Second)
	seedCommittedPosts(t, l, "acc_1", 248)

	// 250th reservation succeeds.
	id250, err := l.Reserve(ctx, "acc_1", domain.BucketPosts, "op_250")
	if err != nil {
		t.Fatalf("250th Reserve() = %v, want nil", err)
	}
	if id250 == "" {
		t.Fatal("250th Reserve() returned empty ReservationID")
	}

	u, err := l.Usage(ctx, "acc_1", domain.BucketPosts)
	if err != nil {
		t.Fatalf("Usage() = %v", err)
	}
	if u.Used != 250 || u.Limit != 250 || u.Remaining != 0 {
		t.Errorf("Usage = %+v, want Used=250 Limit=250 Remaining=0", u)
	}
	wantResetsAt := testkit.T0.Add(24 * time.Hour)
	if !u.ResetsAt.Equal(wantResetsAt) {
		t.Errorf("Usage.ResetsAt = %v, want %v", u.ResetsAt, wantResetsAt)
	}

	// 251st reservation fails with *quota.BucketFull and inserts no row.
	_, err = l.Reserve(ctx, "acc_1", domain.BucketPosts, "op_251")
	var bf *quota.BucketFull
	if !errors.As(err, &bf) {
		t.Fatalf("251st Reserve() err = %v, want *quota.BucketFull", err)
	}
	if bf.Bucket != domain.BucketPosts || bf.Limit != 250 || !bf.ResetsAt.Equal(wantResetsAt) {
		t.Errorf("BucketFull = %+v, want Bucket=%s Limit=250 ResetsAt=%v", bf, domain.BucketPosts, wantResetsAt)
	}
	if got := ledgerRowCount(t, db); got != 250 {
		t.Errorf("quota_ledger row count = %d, want 250 (no row inserted on BucketFull)", got)
	}
}

// T-08-01-3
// FR-060 AC2
func TestLedger_WindowBoundaryExactly24h(t *testing.T) {
	ctx := context.Background()
	l, _, clk := newTestLedger(t)

	// Oldest entry at T0, remaining 249 entries at T0+1s.
	firstID, err := l.Reserve(ctx, "acc_1", domain.BucketPosts, "oldest")
	if err != nil {
		t.Fatalf("oldest Reserve: %v", err)
	}
	if err := l.Commit(ctx, firstID); err != nil {
		t.Fatalf("oldest Commit: %v", err)
	}
	clk.Advance(time.Second)
	seedCommittedPosts(t, l, "acc_1", 249)

	// At T0 + 24h - 1ns: oldest entry is still inside (now-24h, now], so bucket is full.
	clk.Set(testkit.T0.Add(24*time.Hour - time.Nanosecond))
	if _, err := l.Reserve(ctx, "acc_1", domain.BucketPosts, "op_before_boundary"); err == nil {
		t.Fatal("Reserve at T0+24h-1ns succeeded, want *quota.BucketFull")
	} else {
		var bf *quota.BucketFull
		if !errors.As(err, &bf) {
			t.Fatalf("Reserve at T0+24h-1ns err = %v, want *quota.BucketFull", err)
		}
	}

	// At T0 + 24h exactly: oldest entry has expired (half-open window), Used=249, Reserve succeeds.
	clk.Advance(time.Nanosecond)
	u, err := l.Usage(ctx, "acc_1", domain.BucketPosts)
	if err != nil {
		t.Fatalf("Usage at T0+24h: %v", err)
	}
	if u.Used != 249 || u.Remaining != 1 {
		t.Errorf("Usage at T0+24h = %+v, want Used=249 Remaining=1", u)
	}
	if _, err := l.Reserve(ctx, "acc_1", domain.BucketPosts, "op_at_boundary"); err != nil {
		t.Fatalf("Reserve at T0+24h = %v, want nil", err)
	}
}

// T-08-01-4
// FR-060 AC1
func TestLedger_CommitReleaseStateMachine(t *testing.T) {
	ctx := context.Background()
	type step struct {
		action  string
		wantErr error
	}
	cases := []struct {
		name      string
		steps     []step
		wantCount int
	}{
		{
			name:      "release_stops_counting",
			steps:     []step{{action: "release"}},
			wantCount: 0,
		},
		{
			name:      "commit_keeps_counting",
			steps:     []step{{action: "commit"}},
			wantCount: 1,
		},
		{
			name:      "double_commit_noop",
			steps:     []step{{action: "commit"}, {action: "commit"}},
			wantCount: 1,
		},
		{
			name:      "double_release_noop",
			steps:     []step{{action: "release"}, {action: "release"}},
			wantCount: 0,
		},
		{
			name:      "commit_after_release_conflict",
			steps:     []step{{action: "release"}, {action: "commit", wantErr: store.ErrConflict}},
			wantCount: 0,
		},
		{
			name:      "release_after_commit_conflict",
			steps:     []step{{action: "commit"}, {action: "release", wantErr: store.ErrConflict}},
			wantCount: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l, _, clk := newTestLedger(t)
			id, err := l.Reserve(ctx, "acc_1", domain.BucketPosts, "op_1")
			if err != nil {
				t.Fatalf("Reserve: %v", err)
			}
			for i, s := range tc.steps {
				var got error
				switch s.action {
				case "commit":
					got = l.Commit(ctx, id)
				case "release":
					got = l.Release(ctx, id)
				}
				if !errors.Is(got, s.wantErr) {
					t.Fatalf("step %d (%s): err = %v, want %v", i, s.action, got, s.wantErr)
				}
			}
			count, err := l.Count(ctx, "acc_1", domain.BucketPosts, clk.Now())
			if err != nil {
				t.Fatalf("Count: %v", err)
			}
			if count != tc.wantCount {
				t.Errorf("Count = %d, want %d", count, tc.wantCount)
			}
		})
	}
}

// T-08-01-5
// FR-060 AC1
func TestLedger_ReserveIdempotentPerOp(t *testing.T) {
	ctx := context.Background()
	l, db, _ := newTestLedger(t)

	id1, err := l.Reserve(ctx, "acc_1", domain.BucketPosts, "op_dup")
	if err != nil {
		t.Fatalf("first Reserve: %v", err)
	}
	id2, err := l.Reserve(ctx, "acc_1", domain.BucketPosts, "op_dup")
	if err != nil {
		t.Fatalf("second Reserve: %v", err)
	}
	if id1 != id2 {
		t.Errorf("second Reserve returned %q, want %q", id2, id1)
	}
	if got := ledgerRowCount(t, db); got != 1 {
		t.Errorf("quota_ledger row count = %d, want 1", got)
	}
	u, err := l.Usage(ctx, "acc_1", domain.BucketPosts)
	if err != nil {
		t.Fatalf("Usage: %v", err)
	}
	if u.Used != 1 {
		t.Errorf("Usage.Used = %d, want 1", u.Used)
	}
}

// T-08-01-6
// FR-060 AC1
// I4
func TestLedger_I4_ApplyPhaseTable(t *testing.T) {
	l, db, _ := newTestLedger(t)
	opIDs := setupAllPhases(t, l, db)

	wantState := map[domain.Phase]string{
		domain.PUBLISHED:         "committed",
		domain.FAILED:            "released",
		domain.CANCELLED:         "released",
		domain.EXPIRED:           "released",
		domain.MISSED:            "released",
		domain.PREPARED:          "reserved",
		domain.APPROVED:          "reserved",
		domain.SCHEDULED:         "reserved",
		domain.CONTAINER_CREATED: "reserved",
		domain.CONTAINER_READY:   "reserved",
		domain.PUBLISHING:        "reserved",
		domain.OUTCOME_UNKNOWN:   "reserved",
	}

	for _, phase := range domain.AllPhases() {
		got := ledgerStateForOp(t, db, opIDs[phase])
		want := wantState[phase]
		if got != want {
			t.Errorf("phase %s: ledger state = %q, want %q", phase, got, want)
		}
	}
}

// T-08-01-7
// FR-060 AC1
// I4
func TestLedger_I4_NoCommittedWithoutPublished(t *testing.T) {
	ctx := context.Background()
	l, db, _ := newTestLedger(t)
	setupAllPhases(t, l, db)

	var violations int
	err := db.SQL().QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM quota_ledger q
		JOIN operations o ON q.op_id = o.id
		WHERE q.state = 'committed' AND o.phase != 'PUBLISHED'
	`).Scan(&violations)
	if err != nil {
		t.Fatalf("I4 join query: %v", err)
	}
	if violations != 0 {
		t.Errorf("I4 violated: found %d committed quota entries for non-PUBLISHED operations", violations)
	}

	var publishedCommitted int
	err = db.SQL().QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM quota_ledger q
		JOIN operations o ON q.op_id = o.id
		WHERE q.state = 'committed' AND o.phase = 'PUBLISHED'
	`).Scan(&publishedCommitted)
	if err != nil {
		t.Fatalf("published join query: %v", err)
	}
	if publishedCommitted != 1 {
		t.Errorf("committed entries for PUBLISHED ops = %d, want 1", publishedCommitted)
	}
}

// T-08-01-8
// FR-060 AC1
func TestLedger_ConcurrentReserve_ExactlyOneWins(t *testing.T) {
	ctx := context.Background()
	l, db, _ := newTestLedger(t)
	seedCommittedPosts(t, l, "acc_1", 249)

	const contenders = 8
	errs := make([]error, contenders)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < contenders; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, errs[idx] = l.Reserve(ctx, "acc_1", domain.BucketPosts, fmt.Sprintf("op_race_%d", idx))
		}(i)
	}
	close(start)
	wg.Wait()

	var winners, full int
	for i, err := range errs {
		var bf *quota.BucketFull
		switch {
		case err == nil:
			winners++
		case errors.As(err, &bf):
			full++
		default:
			t.Errorf("contender %d: unexpected error %v", i, err)
		}
	}
	if winners != 1 || full != contenders-1 {
		t.Fatalf("got %d winners and %d BucketFull, want 1 and %d", winners, full, contenders-1)
	}
	if got := ledgerRowCount(t, db); got != 250 {
		t.Errorf("quota_ledger row count = %d, want 250", got)
	}
}

// T-08-01-9
// FR-060 AC1
func TestLedger_PerAccountIsolation(t *testing.T) {
	ctx := context.Background()
	l, _, _ := newTestLedger(t)
	seedCommittedPosts(t, l, "acc_a", 250)

	// Account A is full.
	if _, err := l.Reserve(ctx, "acc_a", domain.BucketPosts, "op_a_251"); err == nil {
		t.Fatal("Reserve(acc_a) succeeded when full, want *quota.BucketFull")
	} else {
		var bf *quota.BucketFull
		if !errors.As(err, &bf) {
			t.Fatalf("Reserve(acc_a) err = %v, want *quota.BucketFull", err)
		}
	}

	// Account B is unaffected.
	u, err := l.Usage(ctx, "acc_b", domain.BucketPosts)
	if err != nil {
		t.Fatalf("Usage(acc_b): %v", err)
	}
	if u.Used != 0 || u.Remaining != 250 || !u.ResetsAt.IsZero() {
		t.Errorf("Usage(acc_b) = %+v, want Used=0 Remaining=250 ResetsAt=zero", u)
	}
	if _, err := l.Reserve(ctx, "acc_b", domain.BucketPosts, "op_b_1"); err != nil {
		t.Fatalf("Reserve(acc_b) = %v, want nil", err)
	}
}

// T-08-01-10
// FR-060 AC1
func TestLedger_FailedCommitLeavesNoRow(t *testing.T) {
	ctx := context.Background()
	l, db, _ := newTestLedger(t)

	db.FailNextCommit()
	_, err := l.Reserve(ctx, "acc_1", domain.BucketPosts, "op_fail")
	if err == nil {
		t.Fatal("Reserve() = nil with FailNextCommit set, want an error")
	}
	if got := ledgerRowCount(t, db); got != 0 {
		t.Errorf("quota_ledger row count = %d after failed commit, want 0", got)
	}

	// Subsequent Reserve succeeds once the one-shot failure has been consumed.
	if _, err := l.Reserve(ctx, "acc_1", domain.BucketPosts, "op_after_fail"); err != nil {
		t.Fatalf("Reserve() after FailNextCommit = %v, want nil", err)
	}
}

// T-08-01-12
// FR-060 AC1, FR-023 AC3
func TestLedger_CounterOnlyBuckets(t *testing.T) {
	ctx := context.Background()
	l, _, _ := newTestLedger(t)

	for i := 0; i < 2200; i++ {
		if err := l.Record(ctx, "acc_1", domain.BucketKeywordSearch); err != nil {
			t.Fatalf("Record(keyword_search) #%d = %v", i, err)
		}
	}
	// 2201st Record succeeds without blocking.
	if err := l.Record(ctx, "acc_1", domain.BucketKeywordSearch); err != nil {
		t.Fatalf("2201st Record(keyword_search) = %v, want nil", err)
	}

	got, err := l.Count(ctx, "acc_1", domain.BucketKeywordSearch, testkit.T0)
	if err != nil {
		t.Fatalf("Count(T0): %v", err)
	}
	if got != 2201 {
		t.Errorf("Count(T0) = %d, want 2201", got)
	}

	gotAfter, err := l.Count(ctx, "acc_1", domain.BucketKeywordSearch, testkit.T0.Add(24*time.Hour+time.Second))
	if err != nil {
		t.Fatalf("Count(T0+24h+1s): %v", err)
	}
	if gotAfter != 0 {
		t.Errorf("Count(T0+24h+1s) = %d, want 0", gotAfter)
	}

	if _, err := l.Reserve(ctx, "acc_1", domain.BucketKeywordSearch, "op_kw"); !errors.Is(err, quota.ErrCounterOnlyBucket) {
		t.Errorf("Reserve(keyword_search) = %v, want ErrCounterOnlyBucket", err)
	}

	for _, b := range []domain.Bucket{domain.BucketPosts, domain.BucketReplies, domain.BucketDeletes} {
		if err := l.Record(ctx, "acc_1", b); !errors.Is(err, quota.ErrNotCounterBucket) {
			t.Errorf("Record(%s) = %v, want ErrNotCounterBucket", b, err)
		}
	}

	if err := l.Record(ctx, "acc_1", domain.BucketLocationSearch); err != nil {
		t.Errorf("Record(location_search) = %v, want nil", err)
	}
	locCount, err := l.Count(ctx, "acc_1", domain.BucketLocationSearch, testkit.T0)
	if err != nil {
		t.Fatalf("Count(location_search): %v", err)
	}
	if locCount != 1 {
		t.Errorf("Count(location_search) = %d, want 1", locCount)
	}
}
