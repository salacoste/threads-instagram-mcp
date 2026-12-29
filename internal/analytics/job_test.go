package analytics_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/analytics"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

type fakeAccountLister struct {
	accts []analytics.AccountWithPrincipal
}

func (f *fakeAccountLister) ListActiveAccounts(_ context.Context) ([]analytics.AccountWithPrincipal, error) {
	return f.accts, nil
}

type failingResolver struct {
	failAccountID string
	err           error
	inner         analytics.ClientResolver
}

func (r *failingResolver) ThreadsReader(ctx context.Context, principalID string, acct analytics.AccountTarget) (analytics.ThreadsReader, error) {
	if acct.AccountID == r.failAccountID {
		return nil, r.err
	}
	return r.inner.ThreadsReader(ctx, principalID, acct)
}

func (r *failingResolver) InstagramReader(ctx context.Context, principalID string, acct analytics.AccountTarget) (analytics.InstagramReader, error) {
	if acct.AccountID == r.failAccountID {
		return nil, r.err
	}
	return r.inner.InstagramReader(ctx, principalID, acct)
}

func TestRunPeriodicSnapshots_IsolatesPerAccountFailure(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	st := analytics.NewStore(db.DB, clk, nil)

	res := &failingResolver{
		failAccountID: "acc_broken",
		err:           errs.New(errs.CodeReauthRequired, "token expired"),
		inner: &fakeResolver{
			th: &fakeThreadsReader{followersCount: 500},
			ig: &fakeIGReader{me: instagram.Me{ID: "ig_1", FollowersCount: 1000}},
		},
	}
	collector := analytics.NewCollector(st, res, clk, nil)
	lister := &fakeAccountLister{
		accts: []analytics.AccountWithPrincipal{
			{
				PrincipalID: "pr_1",
				Account:     analytics.AccountTarget{AccountID: "acc_broken", Handle: "broken", Platform: analytics.PlatformThreads},
			},
			{
				PrincipalID: "pr_1",
				Account:     analytics.AccountTarget{AccountID: "acc_ok", Handle: "healthy", Platform: analytics.PlatformInstagram},
			},
		},
	}

	summary, err := analytics.RunPeriodicSnapshots(ctx, collector, lister, 0)
	if err != nil {
		t.Fatalf("RunPeriodicSnapshots = %v", err)
	}
	if summary.Attempted != 2 || summary.Succeeded != 1 || summary.Failed != 1 {
		t.Fatalf("summary = %+v, want attempted=2 succeeded=1 failed=1", summary)
	}
	if summary.APICallsMade != 2 {
		t.Fatalf("APICallsMade = %d, want 2", summary.APICallsMade)
	}
}

func TestNewSnapshotJobHandler_TargetedAndFleet(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	st := analytics.NewStore(db.DB, clk, nil)

	inner := &fakeResolver{
		th: &fakeThreadsReader{followersCount: 777},
		ig: &fakeIGReader{me: instagram.Me{ID: "ig_1", FollowersCount: 999}},
	}
	collector := analytics.NewCollector(st, inner, clk, nil)
	lister := &fakeAccountLister{
		accts: []analytics.AccountWithPrincipal{
			{PrincipalID: "pr_1", Account: analytics.AccountTarget{AccountID: "acc_th", Handle: "th", Platform: analytics.PlatformThreads}},
		},
	}

	handler := analytics.NewSnapshotJobHandler(collector, lister, 0)

	// 1. Fleet-wide pass (empty payload).
	res := handler(ctx, jobs.Record{Kind: analytics.JobKindAnalyticsSnapshot})
	if res.Outcome != jobs.OutcomeDone {
		t.Fatalf("fleet job outcome = %v, err=%v, want Done", res.Outcome, res.Err)
	}

	// 2. Targeted single-account pass.
	zero := 0
	raw, _ := json.Marshal(analytics.SnapshotJobPayload{
		PrincipalID:        "pr_1",
		AccountID:          "acc_ig",
		Handle:             "ig",
		Platform:           analytics.PlatformInstagram,
		IncludeRecentMedia: &zero,
	})
	res = handler(ctx, jobs.Record{Kind: analytics.JobKindAnalyticsSnapshot, PayloadJSON: raw})
	if res.Outcome != jobs.OutcomeDone {
		t.Fatalf("targeted job outcome = %v, err=%v, want Done", res.Outcome, res.Err)
	}

	// 3. Invalid JSON payload fails terminally (no retry).
	res = handler(ctx, jobs.Record{Kind: analytics.JobKindAnalyticsSnapshot, PayloadJSON: json.RawMessage(`{bad`)})
	if res.Outcome != jobs.OutcomeFail {
		t.Fatalf("bad payload outcome = %v, want Fail", res.Outcome)
	}

	// 4. Retryable error triggers OutcomeRetry.
	retryCollector := analytics.NewCollector(st, &failingResolver{
		failAccountID: "acc_retry",
		err:           errors.New("transient network timeout"),
		inner:         inner,
	}, clk, nil)
	retryHandler := analytics.NewSnapshotJobHandler(retryCollector, lister, 0)
	retryPayload, _ := json.Marshal(analytics.SnapshotJobPayload{
		PrincipalID: "pr_1",
		AccountID:   "acc_retry",
		Platform:    analytics.PlatformThreads,
	})
	res = retryHandler(ctx, jobs.Record{Kind: analytics.JobKindAnalyticsSnapshot, PayloadJSON: retryPayload})
	if res.Outcome != jobs.OutcomeRetry {
		t.Fatalf("transient error outcome = %v, want Retry", res.Outcome)
	}
}
