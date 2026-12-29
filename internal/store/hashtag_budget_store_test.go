package store_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// TestHashtagBudget_30LimitCacheAndExpiry verifies the rolling 30 unique hashtags per 7-day
// window budget across SQLite WAL and PostgreSQL 17 (STORY-22-02 / FR-207).
func TestHashtagBudget_30LimitCacheAndExpiry(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	budget := store.NewHashtagBudgetStore(db.DB)

	const (
		principal = "pr_1"
		account   = "acc_ig_1"
	)

	// Fresh status: 0/30 used, 30 remaining, zero ResetsAt.
	st, err := budget.BudgetStatus(ctx, principal, account, testkit.T0)
	if err != nil {
		t.Fatalf("BudgetStatus(empty) = %v", err)
	}
	if st.Used != 0 || st.Limit != store.IGHashtagBudgetLimit || st.Remaining != 30 || !st.ResetsAt.IsZero() {
		t.Fatalf("initial status = %+v, want {Used:0 Limit:30 Remaining:30 ResetsAt:zero}", st)
	}

	// Reserve 30 distinct hashtags, spaced 1 minute apart starting at T0.
	// Include a non-ASCII NFC tag to verify Unicode storage parity.
	var fetchCalls atomic.Int64
	for i := 0; i < 30; i++ {
		tag := fmt.Sprintf("tag_%02d", i)
		if i == 5 {
			tag = "москва"
		}
		at := testkit.T0.Add(time.Duration(i) * time.Minute)
		wantID := fmt.Sprintf("ht_%02d", i)

		res, err := budget.LookupOrReserve(ctx, principal, account, tag, at, func(context.Context) (string, error) {
			fetchCalls.Add(1)
			return wantID, nil
		})
		if err != nil {
			t.Fatalf("LookupOrReserve(%d, %q) = %v", i, tag, err)
		}
		if res.HashtagID != wantID {
			t.Errorf("LookupOrReserve(%d) HashtagID = %q, want %q", i, res.HashtagID, wantID)
		}
		if res.Cached {
			t.Errorf("LookupOrReserve(%d) Cached = true, want false", i)
		}
		if res.Status.Used != i+1 || res.Status.Remaining != 30-(i+1) || res.Status.Limit != 30 {
			t.Errorf("LookupOrReserve(%d) status = %+v, want Used=%d Remaining=%d", i, res.Status, i+1, 30-(i+1))
		}
		wantReset := testkit.T0.Add(store.IGHashtagBudgetWindow)
		if !res.Status.ResetsAt.Equal(wantReset) {
			t.Errorf("LookupOrReserve(%d) ResetsAt = %v, want %v", i, res.Status.ResetsAt, wantReset)
		}
	}
	if got := fetchCalls.Load(); got != 30 {
		t.Fatalf("fetchCalls = %d, want 30", got)
	}

	// Re-querying an already-cached hashtag within 7d returns cached ID at 0 budget cost and 0 fetch calls.
	atCached := testkit.T0.Add(2 * time.Hour)
	cachedRes, err := budget.LookupOrReserve(ctx, principal, account, "москва", atCached, func(context.Context) (string, error) {
		fetchCalls.Add(1)
		return "should_not_be_called", nil
	})
	if err != nil {
		t.Fatalf("LookupOrReserve(cached) = %v", err)
	}
	if !cachedRes.Cached || cachedRes.HashtagID != "ht_05" || cachedRes.Status.Used != 30 || cachedRes.Status.Remaining != 0 {
		t.Fatalf("cached result = %+v, want Cached=true HashtagID=ht_05 Used=30 Remaining=0", cachedRes)
	}
	if got := fetchCalls.Load(); got != 30 {
		t.Fatalf("fetchCalls after cache hit = %d, want 30", got)
	}

	// 31st distinct hashtag fails fast with errs.CodeQuotaExceeded and exact resets_at, without calling fetchIDFn.
	wantReset := testkit.T0.Add(store.IGHashtagBudgetWindow)
	_, err = budget.LookupOrReserve(ctx, principal, account, "tag_31", atCached, func(context.Context) (string, error) {
		fetchCalls.Add(1)
		return "ht_31", nil
	})
	e, ok := errs.As(err)
	if !ok {
		t.Fatalf("LookupOrReserve(31st) err = %v, want *errs.Error", err)
	}
	if e.Code != errs.CodeQuotaExceeded {
		t.Errorf("code = %q, want %q", e.Code, errs.CodeQuotaExceeded)
	}
	if gotReset, _ := e.Details["resets_at"].(string); gotReset != wantReset.UTC().Format(time.RFC3339) {
		t.Errorf("details.resets_at = %q, want %q", gotReset, wantReset.UTC().Format(time.RFC3339))
	}
	if got := fetchCalls.Load(); got != 30 {
		t.Fatalf("fetchCalls after quota exceeded = %d, want 30", got)
	}

	// 1 second before 7d expiry: oldest entry is still active -> still full.
	justBeforeExpiry := wantReset.Add(-time.Second)
	stBefore, err := budget.BudgetStatus(ctx, principal, account, justBeforeExpiry)
	if err != nil {
		t.Fatalf("BudgetStatus(before expiry) = %v", err)
	}
	if stBefore.Used != 30 || stBefore.Remaining != 0 {
		t.Fatalf("status just before expiry = %+v, want Used=30 Remaining=0", stBefore)
	}

	// At 7d + 1s: oldest entry (tag_00 at T0) expires -> 29 used, 1 remaining, resets_at = T0+1m+7d.
	afterExpiry := wantReset.Add(time.Second)
	wantNextReset := testkit.T0.Add(time.Minute).Add(store.IGHashtagBudgetWindow)
	stAfter, err := budget.BudgetStatus(ctx, principal, account, afterExpiry)
	if err != nil {
		t.Fatalf("BudgetStatus(after expiry) = %v", err)
	}
	if stAfter.Used != 29 || stAfter.Remaining != 1 || !stAfter.ResetsAt.Equal(wantNextReset) {
		t.Fatalf("status after expiry = %+v, want Used=29 Remaining=1 ResetsAt=%v", stAfter, wantNextReset)
	}

	// Fetch error must not consume the newly freed slot.
	boom := errors.New("upstream 500")
	if _, err := budget.LookupOrReserve(ctx, principal, account, "tag_fail", afterExpiry, func(context.Context) (string, error) {
		return "", boom
	}); !errors.Is(err, boom) {
		t.Fatalf("LookupOrReserve(fetch err) = %v, want boom", err)
	}

	// 31st distinct hashtag now succeeds, taking the freed slot.
	res31, err := budget.LookupOrReserve(ctx, principal, account, "tag_31", afterExpiry, func(context.Context) (string, error) {
		fetchCalls.Add(1)
		return "ht_31", nil
	})
	if err != nil {
		t.Fatalf("LookupOrReserve(tag_31 after expiry) = %v", err)
	}
	if res31.Cached || res31.HashtagID != "ht_31" || res31.Status.Used != 30 || res31.Status.Remaining != 0 {
		t.Fatalf("res31 = %+v, want Cached=false HashtagID=ht_31 Used=30 Remaining=0", res31)
	}
	if !res31.Status.ResetsAt.Equal(wantNextReset) {
		t.Errorf("res31 ResetsAt = %v, want %v", res31.Status.ResetsAt, wantNextReset)
	}
}

func TestHashtagBudget_PrincipalAndAccountIsolation(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t, store.WithClock(testkit.FixedClock(testkit.T0)))
	budget := store.NewHashtagBudgetStore(db.DB)

	for i := 0; i < 30; i++ {
		if _, err := budget.LookupOrReserve(ctx, "pr_a", "acc_1", fmt.Sprintf("t_%d", i), testkit.T0, func(context.Context) (string, error) {
			return fmt.Sprintf("id_%d", i), nil
		}); err != nil {
			t.Fatalf("seed pr_a/acc_1 #%d: %v", i, err)
		}
	}

	// Different account under same principal has full 30 budget.
	resOtherAcct, err := budget.LookupOrReserve(ctx, "pr_a", "acc_2", "t_0", testkit.T0, func(context.Context) (string, error) {
		return "id_other_acct", nil
	})
	if err != nil {
		t.Fatalf("LookupOrReserve(pr_a/acc_2) = %v", err)
	}
	if resOtherAcct.Cached || resOtherAcct.Status.Used != 1 || resOtherAcct.Status.Remaining != 29 {
		t.Errorf("pr_a/acc_2 = %+v, want Cached=false Used=1 Remaining=29", resOtherAcct)
	}

	// Different principal with same account_id has full 30 budget.
	resOtherPr, err := budget.LookupOrReserve(ctx, "pr_b", "acc_1", "t_0", testkit.T0, func(context.Context) (string, error) {
		return "id_other_pr", nil
	})
	if err != nil {
		t.Fatalf("LookupOrReserve(pr_b/acc_1) = %v", err)
	}
	if resOtherPr.Cached || resOtherPr.Status.Used != 1 || resOtherPr.Status.Remaining != 29 {
		t.Errorf("pr_b/acc_1 = %+v, want Cached=false Used=1 Remaining=29", resOtherPr)
	}
}

func TestHashtagBudget_ConcurrentCapEnforcement(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t, store.WithClock(testkit.FixedClock(testkit.T0)))
	budget := store.NewHashtagBudgetStore(db.DB)

	// Pre-fill 25 slots so only 5 slots remain.
	for i := 0; i < 25; i++ {
		if _, err := budget.LookupOrReserve(ctx, "pr_1", "acc_conc", fmt.Sprintf("seed_%d", i), testkit.T0, func(context.Context) (string, error) {
			return fmt.Sprintf("id_seed_%d", i), nil
		}); err != nil {
			t.Fatalf("seed #%d: %v", i, err)
		}
	}

	const workers = 10
	var (
		wg        sync.WaitGroup
		succeeded atomic.Int64
		exceeded  atomic.Int64
		otherErrs atomic.Int64
	)
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, err := budget.LookupOrReserve(ctx, "pr_1", "acc_conc", fmt.Sprintf("race_%d", idx), testkit.T0.Add(time.Minute), func(context.Context) (string, error) {
				return fmt.Sprintf("id_race_%d", idx), nil
			})
			if err == nil {
				succeeded.Add(1)
				return
			}
			if e, ok := errs.As(err); ok && e.Code == errs.CodeQuotaExceeded {
				exceeded.Add(1)
				return
			}
			otherErrs.Add(1)
			t.Errorf("worker %d unexpected error: %v", idx, err)
		}(i)
	}
	close(start)
	wg.Wait()

	if otherErrs.Load() != 0 {
		t.Fatalf("unexpected errors = %d", otherErrs.Load())
	}
	if succeeded.Load() != 5 || exceeded.Load() != 5 {
		t.Fatalf("concurrent cap: succeeded=%d exceeded=%d, want 5 and 5", succeeded.Load(), exceeded.Load())
	}

	st, err := budget.BudgetStatus(ctx, "pr_1", "acc_conc", testkit.T0.Add(time.Minute))
	if err != nil {
		t.Fatalf("BudgetStatus: %v", err)
	}
	if st.Used != 30 || st.Remaining != 0 {
		t.Fatalf("final status = %+v, want Used=30 Remaining=0", st)
	}
}

func TestHashtagBudget_InvalidArgs(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t, store.WithClock(testkit.FixedClock(testkit.T0)))
	budget := store.NewHashtagBudgetStore(db.DB)
	noop := func(context.Context) (string, error) { return "ht_1", nil }

	cases := []struct {
		name      string
		principal string
		account   string
		tag       string
		fn        func(context.Context) (string, error)
		wantCode  errs.Code
	}{
		{name: "empty-principal", principal: "", account: "acc", tag: "go", fn: noop, wantCode: errs.CodeInvalidArgument},
		{name: "empty-account", principal: "pr", account: "", tag: "go", fn: noop, wantCode: errs.CodeInvalidArgument},
		{name: "empty-tag", principal: "pr", account: "acc", tag: "", fn: noop, wantCode: errs.CodeInvalidArgument},
		{name: "nil-fetch", principal: "pr", account: "acc", tag: "go", fn: nil, wantCode: errs.CodeInternal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := budget.LookupOrReserve(ctx, tc.principal, tc.account, tc.tag, testkit.T0, tc.fn)
			e, ok := errs.As(err)
			if !ok || e.Code != tc.wantCode {
				t.Errorf("err = %v, want code %q", err, tc.wantCode)
			}
		})
	}
}
