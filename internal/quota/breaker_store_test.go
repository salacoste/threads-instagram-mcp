package quota_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func newTestBreaker(t *testing.T, cfg quota.BreakerConfig, withAudit bool) (*quota.Breaker, *quota.Ledger, *testkit.DB, *testkit.Clock, *audit.Log) {
	t.Helper()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	ids := testkit.SeqIDGen()
	ledger := quota.NewLedger(db.DB, clk, ids, quota.DefaultLimits)
	var auditLog *audit.Log
	var appender quota.AuditAppender
	if withAudit {
		auditLog = audit.NewLog(db.DB, audit.WithClock(clk), audit.WithRegistry(obs.NewSecretRegistry()))
		appender = auditLog
	}
	breaker := quota.NewBreaker(db.DB, ledger, clk, appender, cfg)
	return breaker, ledger, db, clk, auditLog
}

// T-08-03-1
// FR-063 AC1
// NFR-QUO-2
func TestBreaker_HourlyTripsAt31(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	breaker, ledger, _, clk, _ := newTestBreaker(t, quota.BreakerConfig{}, false)

	// 30 reservations at T0, T0+1m, ..., T0+29m.
	for i := 0; i < 30; i++ {
		if _, err := ledger.Reserve(ctx, "acc_1", domain.BucketPosts, fmt.Sprintf("op_hr_%02d", i)); err != nil {
			t.Fatalf("Reserve #%d: %v", i, err)
		}
		if i < 29 {
			clk.Advance(time.Minute)
		}
	}
	// Advance to T0+30m for the 31st check.
	clk.Advance(time.Minute)

	err := breaker.Check(ctx, "acc_1", domain.BucketPosts)
	e, ok := errs.As(err)
	if !ok {
		t.Fatalf("Check(31st) = %v, want *errs.Error", err)
	}
	if e.Code != errs.CodeCircuitOpen {
		t.Errorf("code = %q, want %q", e.Code, errs.CodeCircuitOpen)
	}
	if e.Category != errs.CategoryQuota {
		t.Errorf("category = %q, want %q", e.Category, errs.CategoryQuota)
	}
	if got := e.Details["reason"]; got != "max_writes_per_hour" {
		t.Errorf("details.reason = %v, want %q", got, "max_writes_per_hour")
	}
	if got := e.Details["limit"]; got != 30 {
		t.Errorf("details.limit = %v, want 30", got)
	}
	if got := e.Details["count"]; got != 30 {
		t.Errorf("details.count = %v, want 30", got)
	}
	wantReset := testkit.T0.Add(time.Hour).UTC().Format(time.RFC3339)
	if got := e.Details["resets_at"]; got != wantReset {
		t.Errorf("details.resets_at = %v, want %q", got, wantReset)
	}
}

// T-08-03-2
// FR-063 AC2
func TestBreaker_HourlyClosesByWindow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	breaker, ledger, _, clk, _ := newTestBreaker(t, quota.BreakerConfig{}, false)

	for i := 0; i < 30; i++ {
		if _, err := ledger.Reserve(ctx, "acc_1", domain.BucketPosts, fmt.Sprintf("op_win_%02d", i)); err != nil {
			t.Fatalf("Reserve #%d: %v", i, err)
		}
		clk.Advance(time.Minute)
	}
	// At T0+30m, breaker is open.
	if err := breaker.Allow(ctx, "acc_1", domain.BucketPosts); err == nil {
		t.Fatal("Allow() at T0+30m = nil, want circuit_open")
	}

	// Advance to T0+1h: the first write at T0 leaves the (now-1h, now] window.
	clk.Advance(30 * time.Minute)
	if err := breaker.Allow(ctx, "acc_1", domain.BucketPosts); err != nil {
		t.Errorf("Allow() at T0+1h = %v, want nil", err)
	}
}

// T-08-03-3
// FR-063 AC1
func TestBreaker_CountsWriteBucketsOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	breaker, ledger, _, _, _ := newTestBreaker(t, quota.BreakerConfig{}, false)

	// Record 20 location_search entries first; they must NOT count toward the write breaker.
	for i := 0; i < 20; i++ {
		if err := ledger.Record(ctx, "acc_1", domain.BucketLocationSearch); err != nil {
			t.Fatalf("Record(location_search) #%d: %v", i, err)
		}
	}

	// Split 30 writes across posts (10), replies (10), deletes (10).
	for i := 0; i < 10; i++ {
		if _, err := ledger.Reserve(ctx, "acc_1", domain.BucketPosts, fmt.Sprintf("op_p_%02d", i)); err != nil {
			t.Fatalf("Reserve(posts) #%d: %v", i, err)
		}
		if _, err := ledger.Reserve(ctx, "acc_1", domain.BucketReplies, fmt.Sprintf("op_r_%02d", i)); err != nil {
			t.Fatalf("Reserve(replies) #%d: %v", i, err)
		}
		if _, err := ledger.Reserve(ctx, "acc_1", domain.BucketDeletes, fmt.Sprintf("op_d_%02d", i)); err != nil {
			t.Fatalf("Reserve(deletes) #%d: %v", i, err)
		}
	}

	// 31st write in any of the three write buckets is refused.
	for _, b := range []domain.Bucket{domain.BucketPosts, domain.BucketReplies, domain.BucketDeletes} {
		err := breaker.Check(ctx, "acc_1", b)
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeCircuitOpen {
			t.Errorf("Check(%s) = %v, want CodeCircuitOpen", b, err)
		}
	}

	// location_search is never blocked by the write breaker.
	if err := breaker.Check(ctx, "acc_1", domain.BucketLocationSearch); err != nil {
		t.Errorf("Check(location_search) = %v, want nil", err)
	}
}

// T-08-03-4
// FR-063 AC1
func TestBreaker_DailySoftAt80Percent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	breaker, ledger, _, clk, _ := newTestBreaker(t, quota.BreakerConfig{}, false)

	// 200 committed posts spread across 20 hours (10 per hour) so hourly breaker (30/h) never trips.
	for hr := 0; hr < 20; hr++ {
		for j := 0; j < 10; j++ {
			id, err := ledger.Reserve(ctx, "acc_1", domain.BucketPosts, fmt.Sprintf("op_day_%02d_%02d", hr, j))
			if err != nil {
				t.Fatalf("Reserve(%d,%d): %v", hr, j, err)
			}
			if err := ledger.Commit(ctx, id); err != nil {
				t.Fatalf("Commit(%d,%d): %v", hr, j, err)
			}
		}
		if hr < 19 {
			clk.Advance(time.Hour)
		}
	}

	// Status reports DailySoftWarning=true.
	st, err := breaker.Status(ctx, "acc_1", domain.BucketPosts)
	if err != nil {
		t.Fatalf("Status(posts) = %v", err)
	}
	if !st.DailySoftWarning || !st.Open || st.DailySoftLimit != 200 {
		t.Errorf("Status(posts) = %+v, want Open=true DailySoftWarning=true DailySoftLimit=200", st)
	}

	// Posts trips daily_soft at 200.
	err = breaker.Allow(ctx, "acc_1", domain.BucketPosts)
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeCircuitOpen {
		t.Fatalf("Allow(posts) = %v, want CodeCircuitOpen", err)
	}
	if got := e.Details["reason"]; got != "daily_soft" {
		t.Errorf("details.reason = %v, want %q", got, "daily_soft")
	}
	if got := e.Details["limit"]; got != 200 {
		t.Errorf("details.limit = %v, want 200", got)
	}

	// Replies bucket is still allowed.
	if err := breaker.Allow(ctx, "acc_1", domain.BucketReplies); err != nil {
		t.Errorf("Allow(replies) = %v, want nil", err)
	}
}

// T-08-03-5
// FR-063 AC1
func TestBreaker_ReleasedDoNotCount(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	breaker, ledger, _, _, _ := newTestBreaker(t, quota.BreakerConfig{}, false)

	var ids []quota.ReservationID
	for i := 0; i < 30; i++ {
		id, err := ledger.Reserve(ctx, "acc_1", domain.BucketPosts, fmt.Sprintf("op_rel_%02d", i))
		if err != nil {
			t.Fatalf("Reserve #%d: %v", i, err)
		}
		ids = append(ids, id)
	}
	for i := 0; i < 5; i++ {
		if err := ledger.Release(ctx, ids[i]); err != nil {
			t.Fatalf("Release #%d: %v", i, err)
		}
	}

	// Only 25 active reservations remain -> allowed.
	if err := breaker.Check(ctx, "acc_1", domain.BucketPosts); err != nil {
		t.Errorf("Check() with 25 active + 5 released = %v, want nil", err)
	}
}

// T-08-03-6
// FR-063 AC2
func TestBreaker_ResetClearsTripAndSurvivesRestart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	breaker, ledger, db, clk, _ := newTestBreaker(t, quota.BreakerConfig{}, false)

	for i := 0; i < 30; i++ {
		if _, err := ledger.Reserve(ctx, "acc_1", domain.BucketPosts, fmt.Sprintf("op_rst_%02d", i)); err != nil {
			t.Fatalf("Reserve #%d: %v", i, err)
		}
	}
	clk.Advance(time.Minute)

	if err := breaker.Check(ctx, "acc_1", domain.BucketPosts); err == nil {
		t.Fatal("expected tripped breaker before reset")
	}

	if err := breaker.Reset(ctx, "acc_1", "human", "approved burst"); err != nil {
		t.Fatalf("Reset() = %v", err)
	}

	// Construct a fresh Breaker instance (simulating process restart) to prove state is DB-derived.
	restarted := quota.NewBreaker(db.DB, ledger, clk, nil, quota.BreakerConfig{})
	if err := restarted.Check(ctx, "acc_1", domain.BucketPosts); err != nil {
		t.Errorf("Check() after Reset on restarted breaker = %v, want nil", err)
	}
}

// T-08-03-8
// FR-070 AC1
func TestBreaker_AuditTripAndReset(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	breaker, ledger, db, clk, _ := newTestBreaker(t, quota.BreakerConfig{}, true)

	for i := 0; i < 30; i++ {
		if _, err := ledger.Reserve(ctx, "acc_1", domain.BucketPosts, fmt.Sprintf("op_aud_%02d", i)); err != nil {
			t.Fatalf("Reserve #%d: %v", i, err)
		}
	}
	clk.Advance(time.Minute)

	// Two refused checks in the same trip window must emit only ONE trip audit entry.
	for attempt := 0; attempt < 2; attempt++ {
		if err := breaker.Check(ctx, "acc_1", domain.BucketPosts); err == nil {
			t.Fatalf("attempt %d: expected circuit_open", attempt)
		}
	}

	clk.Advance(time.Minute)
	if err := breaker.Reset(ctx, "acc_1", "human", "manual reset via cli"); err != nil {
		t.Fatalf("Reset() = %v", err)
	}

	// Verify hash chain integrity.
	n, firstBad, err := audit.Verify(ctx, db.DB)
	if err != nil {
		t.Fatalf("audit.Verify() = %v", err)
	}
	if firstBad != 0 {
		t.Fatalf("audit.Verify() firstBad = %d, want 0", firstBad)
	}
	if n != 2 {
		t.Fatalf("audit.Verify() count = %d, want 2 (1 trip + 1 reset)", n)
	}

	page, err := audit.Query(ctx, db.DB, audit.QueryFilter{Target: "acc_1"})
	if err != nil {
		t.Fatalf("audit.Query() = %v", err)
	}
	if len(page.Items) != 2 {
		t.Fatalf("audit.Query() len = %d, want 2", len(page.Items))
	}
	// Descending order: seq 2 is breaker.reset, seq 1 is quota.breaker_tripped.
	if page.Items[0].Action != audit.ActBreakerReset || page.Items[0].Actor != "human" {
		t.Errorf("newest audit entry = %+v, want action=%q actor=%q", page.Items[0], audit.ActBreakerReset, "human")
	}
	if page.Items[1].Action != quota.ActBreakerTripped {
		t.Errorf("first audit entry = %+v, want action=%q", page.Items[1], quota.ActBreakerTripped)
	}
}
