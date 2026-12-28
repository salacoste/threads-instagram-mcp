package quota_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

type fakeLimitSource struct {
	mu       sync.Mutex
	calls    int
	snap     domain.LimitSnapshot
	err      error
	failOnce error
}

func (f *fakeLimitSource) PublishingLimit(_ context.Context, _ string) (domain.LimitSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.failOnce != nil {
		err := f.failOnce
		f.failOnce = nil
		return domain.LimitSnapshot{}, err
	}
	if f.err != nil {
		return domain.LimitSnapshot{}, f.err
	}
	return f.snap, nil
}

func (f *fakeLimitSource) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeLimitSource) SetSnapshot(snap domain.LimitSnapshot) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snap = snap
}

func seedSnapshotRow(t *testing.T, db *testkit.DB, acct string, bucket domain.Bucket, at time.Time, usage int, configJSON string) {
	t.Helper()
	_, err := db.SQL().ExecContext(context.Background(), `
		INSERT INTO quota_snapshots (account_id, at, quota_usage, config_json, bucket, exhausted_until)
		VALUES (?, ?, ?, ?, ?, '')
	`, acct, at.UTC().Format("2006-01-02T15:04:05.000000000Z"), usage, configJSON, string(bucket))
	if err != nil {
		t.Fatalf("seeding quota_snapshots: %v", err)
	}
}

func snapshotRowCount(t *testing.T, db *testkit.DB, acct string, bucket domain.Bucket) int {
	t.Helper()
	var n int
	err := db.SQL().QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM quota_snapshots WHERE account_id = ? AND bucket = ?`,
		acct, string(bucket),
	).Scan(&n)
	if err != nil {
		t.Fatalf("counting quota_snapshots: %v", err)
	}
	return n
}

func newTestGuard(t *testing.T, src quota.LimitSource, opts ...quota.GuardOption) (*quota.Guard, *quota.Ledger, *testkit.DB, *testkit.Clock) {
	t.Helper()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	ids := testkit.SeqIDGen()
	ledger := quota.NewLedger(db.DB, clk, ids, quota.DefaultLimits)
	guard := quota.NewGuard(db.DB, ledger, src, clk, quota.GuardConfig{}, opts...)
	return guard, ledger, db, clk
}

// T-08-02-1
// FR-061 AC1
func TestFlow_GuardNoRefreshAboveTenPercent_None(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	src := &fakeLimitSource{snap: domain.LimitSnapshot{QuotaUsage: 224, QuotaTotal: 250}}
	guard, ledger, db, clk := newTestGuard(t, src)

	seedCommittedPosts(t, ledger, "acc_1", 224)
	seedSnapshotRow(t, db, "acc_1", domain.BucketPosts, clk.Now(), 224, `{"quota_usage":224,"quota_total":250}`)
	clk.Advance(5 * time.Minute)

	resID, err := guard.Reserve(ctx, "acc_1", domain.BucketPosts, "op_225")
	if err != nil {
		t.Fatalf("Reserve() = %v, want nil", err)
	}
	if resID == "" {
		t.Fatal("Reserve() returned empty ReservationID")
	}
	if got := src.Calls(); got != 0 {
		t.Errorf("PublishingLimit calls = %d, want 0", got)
	}
}

// T-08-02-2
// FR-061 AC1
func TestFlow_GuardRefreshAtTenPercent_None(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	src := &fakeLimitSource{snap: domain.LimitSnapshot{QuotaUsage: 225, QuotaTotal: 250}}
	guard, ledger, db, clk := newTestGuard(t, src)

	seedCommittedPosts(t, ledger, "acc_1", 225)
	seedSnapshotRow(t, db, "acc_1", domain.BucketPosts, clk.Now(), 225, `{"quota_usage":225,"quota_total":250}`)
	clk.Advance(time.Minute)

	beforeRows := snapshotRowCount(t, db, "acc_1", domain.BucketPosts)
	resID, err := guard.Reserve(ctx, "acc_1", domain.BucketPosts, "op_226")
	if err != nil {
		t.Fatalf("Reserve() = %v, want nil", err)
	}
	if resID == "" {
		t.Fatal("Reserve() returned empty ReservationID")
	}
	if got := src.Calls(); got != 1 {
		t.Errorf("PublishingLimit calls = %d, want 1", got)
	}
	if afterRows := snapshotRowCount(t, db, "acc_1", domain.BucketPosts); afterRows != beforeRows+1 {
		t.Errorf("quota_snapshots rows = %d, want %d", afterRows, beforeRows+1)
	}
}

// T-08-02-3
// FR-061 AC1
func TestFlow_GuardRefreshWhenSnapshotStale_None(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		seedSnap    bool
		advance     time.Duration
		wantCalls   int
	}{
		{name: "15m", seedSnap: true, advance: 15 * time.Minute, wantCalls: 0},
		{name: "15m1s", seedSnap: true, advance: 15*time.Minute + time.Second, wantCalls: 1},
		{name: "no-snapshot", seedSnap: false, advance: 0, wantCalls: 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			src := &fakeLimitSource{snap: domain.LimitSnapshot{QuotaUsage: 150, QuotaTotal: 250}}
			guard, ledger, db, clk := newTestGuard(t, src)

			// 150 used -> 100 remaining (> 10% threshold of 25).
			seedCommittedPosts(t, ledger, "acc_1", 150)
			if tc.seedSnap {
				seedSnapshotRow(t, db, "acc_1", domain.BucketPosts, clk.Now(), 150, `{"quota_usage":150,"quota_total":250}`)
			}
			if tc.advance > 0 {
				clk.Advance(tc.advance)
			}

			if _, err := guard.Reserve(ctx, "acc_1", domain.BucketPosts, "op_stale_test"); err != nil {
				t.Fatalf("Reserve() = %v, want nil", err)
			}
			if got := src.Calls(); got != tc.wantCalls {
				t.Errorf("PublishingLimit calls = %d, want %d", got, tc.wantCalls)
			}
		})
	}
}

// T-08-02-4
// FR-062 AC1
// NFR-QUO-1
func TestFlow_Post251_QuotaExceeded_None(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	src := &fakeLimitSource{snap: domain.LimitSnapshot{QuotaUsage: 250, QuotaTotal: 250}}
	guard, ledger, db, clk := newTestGuard(t, src)

	// Oldest entry at T0, remaining 249 at T0+1s so oldest.at is unambiguously T0.
	firstID, err := ledger.Reserve(ctx, "acc_1", domain.BucketPosts, "seed_0000")
	if err != nil {
		t.Fatalf("first Reserve: %v", err)
	}
	if err := ledger.Commit(ctx, firstID); err != nil {
		t.Fatalf("first Commit: %v", err)
	}
	clk.Advance(time.Second)
	seedCommittedPosts(t, ledger, "acc_1", 249)

	beforeRows := ledgerRowCount(t, db)
	_, err = guard.Reserve(ctx, "acc_1", domain.BucketPosts, "op_251")
	e, ok := errs.As(err)
	if !ok {
		t.Fatalf("Reserve(251) error = %v, want *errs.Error", err)
	}
	if e.Code != errs.CodeQuotaExceeded {
		t.Errorf("code = %q, want %q", e.Code, errs.CodeQuotaExceeded)
	}
	if e.Category != errs.CategoryQuota {
		t.Errorf("category = %q, want %q", e.Category, errs.CategoryQuota)
	}
	if e.Retryable {
		t.Error("Retryable = true, want false")
	}
	if got := e.Details["bucket"]; got != string(domain.BucketPosts) {
		t.Errorf("details.bucket = %v, want %q", got, domain.BucketPosts)
	}
	wantReset := testkit.T0.Add(quota.Window).UTC().Format(time.RFC3339)
	if got := e.Details["resets_at"]; got != wantReset {
		t.Errorf("details.resets_at = %v, want %q", got, wantReset)
	}
	if afterRows := ledgerRowCount(t, db); afterRows != beforeRows {
		t.Errorf("ledger rows changed from %d to %d on refused reserve", beforeRows, afterRows)
	}
}

// T-08-02-5
// FR-062 AC1
func TestFlow_MetaSnapshotOverridesLocal_None(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	src := &fakeLimitSource{snap: domain.LimitSnapshot{QuotaUsage: 250, QuotaTotal: 250}}
	guard, ledger, db, clk := newTestGuard(t, src)

	seedCommittedPosts(t, ledger, "acc_1", 200)
	// Stale snapshot (20m old) forces refresh from Meta, which reports 250/250.
	seedSnapshotRow(t, db, "acc_1", domain.BucketPosts, clk.Now(), 200, `{"quota_usage":200,"quota_total":250}`)
	clk.Advance(20 * time.Minute)

	beforeRows := ledgerRowCount(t, db)
	_, err := guard.Reserve(ctx, "acc_1", domain.BucketPosts, "op_meta_override")
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeQuotaExceeded {
		t.Fatalf("Reserve() = %v, want CodeQuotaExceeded", err)
	}
	if got := src.Calls(); got != 1 {
		t.Errorf("PublishingLimit calls = %d, want 1", got)
	}
	if afterRows := ledgerRowCount(t, db); afterRows != beforeRows {
		t.Errorf("ledger rows = %d, want %d (no reservation inserted)", afterRows, beforeRows)
	}
}

// T-08-02-7
// FR-065 AC1
func TestFlow_MetaLimitMarksBucketExhausted_RateLimit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	src := &fakeLimitSource{snap: domain.LimitSnapshot{QuotaUsage: 1, QuotaTotal: 250}}
	guard, _, _, clk := newTestGuard(t, src)

	// Simulate an upstream RateLimit(Code: 4) error on threads_publish.
	rateLimitErr := errs.New(errs.CodeRateLimited, "meta graph error 4", errs.WithUpstream(errs.UpstreamError{
		Code:    4,
		Message: "(#4) Application request limit reached",
	}))
	if err := guard.ObserveUpstream(ctx, "acc_1", domain.BucketPosts, rateLimitErr); err != nil {
		t.Fatalf("ObserveUpstream() = %v", err)
	}

	// Next Reserve immediately returns quota_exceeded without calling Meta.
	_, err := guard.Reserve(ctx, "acc_1", domain.BucketPosts, "op_after_limit")
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeQuotaExceeded {
		t.Fatalf("Reserve() after ObserveUpstream = %v, want CodeQuotaExceeded", err)
	}
	if got := src.Calls(); got != 0 {
		t.Errorf("PublishingLimit calls while freshly exhausted = %d, want 0", got)
	}

	// After 24h and a fresh snapshot showing usage 0, Reserve succeeds.
	clk.Advance(quota.Window)
	src.SetSnapshot(domain.LimitSnapshot{QuotaUsage: 0, QuotaTotal: 250})

	resID, err := guard.Reserve(ctx, "acc_1", domain.BucketPosts, "op_after_24h")
	if err != nil {
		t.Fatalf("Reserve() after 24h = %v, want nil", err)
	}
	if resID == "" {
		t.Fatal("Reserve() after 24h returned empty ReservationID")
	}
	if got := src.Calls(); got != 1 {
		t.Errorf("PublishingLimit calls after 24h = %d, want 1", got)
	}
}

// T-08-02-9
// FR-061 AC1
func TestFlow_GuardSnapshotFailureFallsBackLocal_Status5xx(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))

	src := &fakeLimitSource{
		failOnce: errs.New(errs.CodeUnavailable, "meta HTTP 503"),
		snap:     domain.LimitSnapshot{QuotaUsage: 10, QuotaTotal: 250},
	}
	guard, ledger, _, _ := newTestGuard(t, src, quota.WithLogger(logger))
	seedCommittedPosts(t, ledger, "acc_1", 10)

	// No snapshot exists, so Guard attempts PublishingLimit, gets 5xx, logs warning,
	// and falls back to local count (240 remaining > 0).
	resID, err := guard.Reserve(ctx, "acc_1", domain.BucketPosts, "op_fallback")
	if err != nil {
		t.Fatalf("Reserve() on 5xx snapshot = %v, want nil", err)
	}
	if resID == "" {
		t.Fatal("Reserve() returned empty ReservationID")
	}
	if got := src.Calls(); got != 1 {
		t.Errorf("PublishingLimit calls = %d, want 1", got)
	}
	if !strings.Contains(logBuf.String(), "falling back to local ledger") {
		t.Errorf("expected warning log on snapshot failure, got %q", logBuf.String())
	}
}

// T-08-03-9
// FR-063 AC1
// NFR-QUO-2
func TestFlow_RunawayAgentStopsAt30_None(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	ids := testkit.SeqIDGen()
	ledger := quota.NewLedger(db.DB, clk, ids, quota.DefaultLimits)
	breaker := quota.NewBreaker(db.DB, ledger, clk, nil, quota.BreakerConfig{})
	src := &fakeLimitSource{snap: domain.LimitSnapshot{QuotaUsage: 0, QuotaTotal: 250}}
	guard := quota.NewGuard(db.DB, ledger, src, clk, quota.GuardConfig{}, quota.WithBreaker(breaker))

	succeeded := 0
	circuitOpen := 0
	for i := 0; i < 40; i++ {
		_, err := guard.Reserve(ctx, "acc_1", domain.BucketPosts, fmt.Sprintf("op_runaway_%02d", i))
		if err == nil {
			succeeded++
		} else {
			e, ok := errs.As(err)
			if !ok || e.Code != errs.CodeCircuitOpen {
				t.Fatalf("attempt %d: error = %v, want CodeCircuitOpen", i+1, err)
			}
			circuitOpen++
		}
		clk.Advance(15 * time.Second)
	}

	if succeeded != 30 {
		t.Errorf("succeeded = %d, want 30", succeeded)
	}
	if circuitOpen != 10 {
		t.Errorf("circuitOpen = %d, want 10", circuitOpen)
	}
	if rows := ledgerRowCount(t, db); rows != 30 {
		t.Errorf("quota_ledger rows = %d, want 30 (attempts 31..40 must not insert rows)", rows)
	}

	// Verify Guard.Status reflects the open breaker and local usage.
	st, err := guard.Status(ctx, "acc_1")
	if err != nil {
		t.Fatalf("Status() = %v", err)
	}
	if st.Breaker == nil || !st.Breaker.Open {
		t.Errorf("Status().Breaker = %+v, want Open=true", st.Breaker)
	}
	if got := st.Buckets[domain.BucketPosts].LocalUsed; got != 30 {
		t.Errorf("Status().Buckets[posts].LocalUsed = %d, want 30", got)
	}
}
