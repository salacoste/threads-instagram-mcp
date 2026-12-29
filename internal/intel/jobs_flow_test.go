package intel_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/intel"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

type fakeDiscoveryClient struct {
	res instagram.BusinessDiscoveryResult
	err error
}

func (f *fakeDiscoveryClient) BusinessDiscovery(context.Context, string, string, int, string) (instagram.BusinessDiscoveryResult, error) {
	return f.res, f.err
}
func (f *fakeDiscoveryClient) GetMedia(context.Context, string) (instagram.MediaDetail, error) {
	return instagram.MediaDetail{}, nil
}
func (f *fakeDiscoveryClient) SearchHashtag(context.Context, string, string) (instagram.HashtagSearchResult, error) {
	return instagram.HashtagSearchResult{}, nil
}
func (f *fakeDiscoveryClient) GetHashtagMedia(context.Context, string, string, string, int, string) (instagram.Page[instagram.HashtagMedia], error) {
	return instagram.Page[instagram.HashtagMedia]{}, nil
}
func (f *fakeDiscoveryClient) ListTags(context.Context, string, int, string) (instagram.Page[instagram.TaggedMedia], error) {
	return instagram.Page[instagram.TaggedMedia]{}, nil
}
func (f *fakeDiscoveryClient) GetMentionedMedia(context.Context, string, string) (instagram.MentionedMedia, error) {
	return instagram.MentionedMedia{}, nil
}
func (f *fakeDiscoveryClient) GetMentionedComment(context.Context, string, string) (instagram.MentionedComment, error) {
	return instagram.MentionedComment{}, nil
}

type fakeThreadsAPI struct {
	threads.ThreadsAPI
	profile threads.PublicProfile
	posts   threads.PostPage
	err     error
}

func (f *fakeThreadsAPI) ProfileLookup(context.Context, string, string) (threads.PublicProfile, error) {
	return f.profile, f.err
}

func (f *fakeThreadsAPI) ProfilePosts(context.Context, string, string, int, string) (threads.PostPage, error) {
	return f.posts, nil
}

type fakeSyncResolver struct {
	igCreds map[string]intel.AccountCredentials
	igDC    map[string]instagram.DiscoveryClient
	thCreds map[string]intel.AccountCredentials
	thAPI   map[string]threads.ThreadsAPI
}

func (r *fakeSyncResolver) ResolveIG(_ context.Context, _, accountID string) (intel.AccountCredentials, instagram.DiscoveryClient, error) {
	c, ok := r.igCreds[accountID]
	if !ok {
		return intel.AccountCredentials{}, nil, errs.New(errs.CodeNotFound, "ig account not found")
	}
	return c, r.igDC[accountID], nil
}

func (r *fakeSyncResolver) ResolveThreads(_ context.Context, _, accountID string) (intel.AccountCredentials, threads.ThreadsAPI, error) {
	c, ok := r.thCreds[accountID]
	if !ok {
		return intel.AccountCredentials{}, nil, errs.New(errs.CodeNotFound, "threads account not found")
	}
	return c, r.thAPI[accountID], nil
}

func intPtr(v int) *int { return &v }

func TestWatchlistSyncer_QuotaDeferral_IGLoginFastFail_AndFallback(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	st := intel.NewStore(db.DB, intel.WithClock(clk))

	usage := intel.NewUsageTracker(time.Hour)
	guard := intel.NewQuotaGuard(db.DB, nil, usage, clk, intel.QuotaGuardConfig{})

	wlIG, err := st.AddWatchlist(ctx, intel.Watchlist{
		PrincipalID:    "pr_1",
		AccountID:      "acc_ig_fb",
		Platform:       intel.PlatformInstagram,
		TargetUsername: "rival_ig",
	})
	if err != nil {
		t.Fatalf("AddWatchlist(IG): %v", err)
	}
	wlIGLogin, err := st.AddWatchlist(ctx, intel.Watchlist{
		PrincipalID:    "pr_1",
		AccountID:      "acc_ig_login",
		Platform:       intel.PlatformInstagram,
		TargetUsername: "rival_ig_login",
	})
	if err != nil {
		t.Fatalf("AddWatchlist(ig_login): %v", err)
	}
	wlThreads, err := st.AddWatchlist(ctx, intel.Watchlist{
		PrincipalID:    "pr_1",
		AccountID:      "acc_th",
		Platform:       intel.PlatformThreads,
		TargetUsername: "rival_threads",
	})
	if err != nil {
		t.Fatalf("AddWatchlist(Threads): %v", err)
	}

	resolver := &fakeSyncResolver{
		igCreds: map[string]intel.AccountCredentials{
			"acc_ig_fb": {
				AccountID:   "acc_ig_fb",
				Platform:    intel.PlatformInstagram,
				MetaUserID:  "17841400001",
				AuthProfile: string(domain.AuthFBLoginPage),
			},
			"acc_ig_login": {
				AccountID:   "acc_ig_login",
				Platform:    intel.PlatformInstagram,
				MetaUserID:  "17841400002",
				AuthProfile: string(domain.AuthIGLogin),
			},
		},
		igDC: map[string]instagram.DiscoveryClient{
			"acc_ig_fb": &fakeDiscoveryClient{
				res: instagram.BusinessDiscoveryResult{
					Username:       "rival_ig",
					Name:           "Rival IG",
					FollowersCount: 25000,
					MediaCount:     120,
					FallbackUsed:   true,
					Media: []instagram.BusinessDiscoveryMedia{
						{ID: "m1", MediaType: "VIDEO", MediaProductType: "REELS", LikeCount: intPtr(500), CommentsCount: intPtr(25), Timestamp: testkit.T0.Add(-24 * time.Hour)},
					},
				},
			},
			"acc_ig_login": &fakeDiscoveryClient{},
		},
		thCreds: map[string]intel.AccountCredentials{
			"acc_th": {AccountID: "acc_th", Platform: intel.PlatformThreads, Token: "tok_th"},
		},
		thAPI: map[string]threads.ThreadsAPI{
			"acc_th": &fakeThreadsAPI{
				profile: threads.PublicProfile{
					Username:      "rival_threads",
					FollowerCount: 8000,
					LikesCount:    400,
					RepliesCount:  50,
					RepostsCount:  30,
					QuotesCount:   20,
					ViewsCount:    10000,
				},
			},
		},
	}

	syncer := intel.NewWatchlistSyncer(st, resolver, guard, nil, clk)
	handler := syncer.NewJobHandler()

	// 1. IG BUC header >= 60% defers job by +15m via jobs.RescheduleAt.
	h := http.Header{}
	h.Set("X-Business-Use-Case-Usage", `{"17841400001":[{"call_count":65,"total_cputime":12,"total_time":18}]}`)
	usage.RecordHeaders("acc_ig_fb", h, clk.Now())

	payloadIG, _ := json.Marshal(intel.WatchlistPollPayload{PrincipalID: "pr_1", WatchlistID: wlIG.ID})
	res := handler(ctx, jobs.Record{Kind: intel.JobKindWatchlistPoll, PayloadJSON: payloadIG})
	if res.Outcome != jobs.OutcomeReschedule {
		t.Fatalf("expected OutcomeReschedule on IG 65%% BUC, got %v", res.Outcome)
	}
	if want := clk.Now().Add(15 * time.Minute); !res.RunAt.Equal(want) {
		t.Fatalf("RunAt = %v, want %v", res.RunAt, want)
	}

	// 2. Clear BUC pressure -> sync succeeds and preserves FallbackUsed=true.
	usage.RecordObservation("acc_ig_fb", intel.UsageObservation{CallCount: 20, ObservedAt: clk.Now()})
	res = handler(ctx, jobs.Record{Kind: intel.JobKindWatchlistPoll, PayloadJSON: payloadIG})
	if res.Outcome != jobs.OutcomeDone {
		t.Fatalf("expected OutcomeDone after BUC drops, got %v (err=%v)", res.Outcome, res.Err)
	}
	snaps, err := st.ListSnapshots(ctx, "pr_1", wlIG.ID, time.Time{}, time.Time{})
	if err != nil || len(snaps) != 1 || !snaps[0].FallbackUsed {
		t.Fatalf("expected 1 snapshot with FallbackUsed=true, got %+v (err=%v)", snaps, err)
	}

	// 3. Threads 24h profile_lookup >= 70% (>= 700/1000) defers job by +1h.
	guard.WithProfileLookupCounter(func(context.Context, string, time.Time) (int, error) {
		return 700, nil
	})
	payloadTh, _ := json.Marshal(intel.WatchlistPollPayload{PrincipalID: "pr_1", WatchlistID: wlThreads.ID})
	res = handler(ctx, jobs.Record{Kind: intel.JobKindWatchlistPoll, PayloadJSON: payloadTh})
	if res.Outcome != jobs.OutcomeReschedule {
		t.Fatalf("expected OutcomeReschedule on Threads 700/1000, got %v", res.Outcome)
	}
	if want := clk.Now().Add(time.Hour); !res.RunAt.Equal(want) {
		t.Fatalf("RunAt = %v, want %v", res.RunAt, want)
	}

	// 4. Lower Threads usage and run SyncBatch with ig_login + valid Threads target:
	// ig_login must fast-fail to status='error' WITHOUT aborting the sibling Threads target.
	guard.WithProfileLookupCounter(func(context.Context, string, time.Time) (int, error) {
		return 100, nil
	})
	outcomes := syncer.SyncBatch(ctx, "pr_1", []string{wlIGLogin.ID, wlThreads.ID})
	if len(outcomes) != 2 {
		t.Fatalf("expected 2 outcomes, got %d", len(outcomes))
	}
	if outcomes[0].Status != intel.StatusError || outcomes[0].ErrorCode != string(errs.CodeUnsupportedProfile) {
		t.Fatalf("expected ig_login unsupported_profile error, got %+v", outcomes[0])
	}
	if outcomes[1].Status != "synced" || outcomes[1].FollowersCount != 8000 {
		t.Fatalf("expected sibling Threads watchlist to sync, got %+v", outcomes[1])
	}

	// Verify ig_login watchlist persisted status='error'.
	failedWL, err := st.GetWatchlist(ctx, "pr_1", wlIGLogin.ID)
	if err != nil || failedWL.Status != intel.StatusError || failedWL.LastError != string(errs.CodeUnsupportedProfile) {
		t.Fatalf("expected persisted status=error/unsupported_profile, got %+v (err=%v)", failedWL, err)
	}

	// 5. Verify deterministic DedupeKey format.
	gotKey := intel.WatchlistDedupeKey("wl_123", time.Date(2026, 6, 15, 14, 30, 0, 0, time.UTC))
	if gotKey != "intel:wl:wl_123:20260615T14" {
		t.Fatalf("DedupeKey = %q, want intel:wl:wl_123:20260615T14", gotKey)
	}
}
