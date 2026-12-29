package analytics_test

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/analytics"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

type fakeThreadsReader struct {
	posts          []threads.Post
	followersCount int
	inflight       atomic.Int64
	maxInflight    atomic.Int64
	delay          time.Duration
}

func (f *fakeThreadsReader) Me(_ context.Context) (threads.Profile, error) {
	return threads.Profile{ID: "th_u1", Username: "creator_th"}, nil
}

func (f *fakeThreadsReader) UserInsights(_ context.Context, _ string, _ threads.UserInsightsOptions) ([]threads.InsightMetric, error) {
	return []threads.InsightMetric{
		{Name: "followers_count", TotalValue: &threads.InsightValue{Value: f.followersCount}},
		{Name: "views", TotalValue: &threads.InsightValue{Value: 12000}},
		{Name: "likes", TotalValue: &threads.InsightValue{Value: 600}},
		{Name: "replies", TotalValue: &threads.InsightValue{Value: 120}},
	}, nil
}

func (f *fakeThreadsReader) ListPosts(_ context.Context, _ string, opts threads.ListPostsOptions) (threads.PostPage, error) {
	posts := f.posts
	if opts.Limit > 0 && len(posts) > opts.Limit {
		posts = posts[:opts.Limit]
	}
	return threads.PostPage{Posts: posts}, nil
}

func (f *fakeThreadsReader) MediaInsights(_ context.Context, _ string, _ []string) ([]threads.InsightMetric, error) {
	cur := f.inflight.Add(1)
	for {
		prev := f.maxInflight.Load()
		if cur <= prev || f.maxInflight.CompareAndSwap(prev, cur) {
			break
		}
	}
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	f.inflight.Add(-1)
	return []threads.InsightMetric{
		{Name: "views", TotalValue: &threads.InsightValue{Value: 1000}},
		{Name: "likes", TotalValue: &threads.InsightValue{Value: 50}},
		{Name: "replies", TotalValue: &threads.InsightValue{Value: 10}},
	}, nil
}

type fakeIGReader struct {
	me          instagram.Me
	media       []instagram.Media
	inflight    atomic.Int64
	maxInflight atomic.Int64
	delay       time.Duration
}

func (f *fakeIGReader) Me(_ context.Context) (instagram.Me, error) {
	return f.me, nil
}

func (f *fakeIGReader) ListMedia(_ context.Context, limit int, _ string) (instagram.Page[instagram.Media], error) {
	items := f.media
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	return instagram.Page[instagram.Media]{Items: items}, nil
}

func (f *fakeIGReader) GetInsights(_ context.Context, _ string, req instagram.InsightsRequest) (instagram.Insights, error) {
	if req.MediaID != "" {
		cur := f.inflight.Add(1)
		for {
			prev := f.maxInflight.Load()
			if cur <= prev || f.maxInflight.CompareAndSwap(prev, cur) {
				break
			}
		}
		if f.delay > 0 {
			time.Sleep(f.delay)
		}
		f.inflight.Add(-1)
		reach, likes, comments, total := 2000, 120, 30, 150
		return instagram.Insights{
			Scope: "media",
			Values: []instagram.InsightMetric{
				{Metric: "reach", Value: &reach},
				{Metric: "likes", Value: &likes},
				{Metric: "comments", Value: &comments},
				{Metric: "total_interactions", Value: &total},
			},
		}, nil
	}
	reach, views, total := 25000, 31000, 1800
	return instagram.Insights{
		Scope: "account",
		Values: []instagram.InsightMetric{
			{Metric: "reach", Value: &reach},
			{Metric: "views", Value: &views},
			{Metric: "total_interactions", Value: &total},
		},
	}, nil
}

type fakeResolver struct {
	th analytics.ThreadsReader
	ig analytics.InstagramReader
}

func (r *fakeResolver) ThreadsReader(_ context.Context, _ string, _ analytics.AccountTarget) (analytics.ThreadsReader, error) {
	return r.th, nil
}

func (r *fakeResolver) InstagramReader(_ context.Context, _ string, _ analytics.AccountTarget) (analytics.InstagramReader, error) {
	return r.ig, nil
}

func TestCollector_ThreadsCapAndBoundedConcurrency(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	st := analytics.NewStore(db.DB, clk, nil)

	// Create 65 posts; requesting 99 must cap at 50!
	posts := make([]threads.Post, 65)
	for i := range posts {
		posts[i] = threads.Post{
			ID:        fmt.Sprintf("th_post_%02d", i),
			MediaType: "TEXT_POST",
			Text:      fmt.Sprintf("Post %d", i),
			Timestamp: testkit.T0.Add(-time.Duration(i) * time.Hour).Format(time.RFC3339),
		}
	}

	thReader := &fakeThreadsReader{
		posts:          posts,
		followersCount: 4200,
		delay:          3 * time.Millisecond,
	}
	collector := analytics.NewCollector(st, &fakeResolver{th: thReader}, clk, nil)

	snap, apiCalls, err := collector.CaptureAccount(ctx, "pr_1", analytics.AccountTarget{
		AccountID:  "acc_th_1",
		Handle:     "creator_th",
		Platform:   analytics.PlatformThreads,
		MetaUserID: "th_u1",
	}, 99)
	if err != nil {
		t.Fatalf("CaptureAccount = %v", err)
	}

	if len(snap.MediaMetrics) != analytics.MaxRecentMedia {
		t.Fatalf("sampled media = %d, want capped %d", len(snap.MediaMetrics), analytics.MaxRecentMedia)
	}
	// Exact API calls: 1 (UserInsights) + 1 (ListPosts) + 50 (MediaInsights) = 52.
	if apiCalls != 52 {
		t.Fatalf("apiCalls = %d, want 52", apiCalls)
	}
	if maxInflight := thReader.maxInflight.Load(); maxInflight > analytics.MaxMetaConcurrency {
		t.Fatalf("max concurrent Meta calls = %d, want <= %d", maxInflight, analytics.MaxMetaConcurrency)
	}
	if snap.FollowersCount != 4200 {
		t.Fatalf("followers = %d, want 4200", snap.FollowersCount)
	}

	// Verify persisted to store.
	persisted, err := st.Latest(ctx, "pr_1", "acc_th_1", analytics.PlatformThreads)
	if err != nil || persisted == nil || persisted.ID != snap.ID {
		t.Fatalf("persisted snapshot = %+v, err=%v, want ID=%s", persisted, err, snap.ID)
	}
}

func TestCollector_InstagramAndZeroMediaCap(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	st := analytics.NewStore(db.DB, clk, nil)

	media := make([]instagram.Media, 12)
	for i := range media {
		media[i] = instagram.Media{
			ID:               fmt.Sprintf("ig_m_%02d", i),
			MediaType:        "VIDEO",
			MediaProductType: "REELS",
			Caption:          fmt.Sprintf("Reel %d", i),
			Timestamp:        testkit.T0.Add(-time.Duration(i) * 2 * time.Hour),
		}
	}

	igReader := &fakeIGReader{
		me: instagram.Me{
			ID:             "ig_u1",
			Username:       "creator_ig",
			FollowersCount: 18500,
			MediaCount:     140,
		},
		media: media,
		delay: 2 * time.Millisecond,
	}
	collector := analytics.NewCollector(st, &fakeResolver{ig: igReader}, clk, nil)

	// Zero media cap: only Me + Account GetInsights = 2 API calls.
	snap0, calls0, err := collector.CaptureAccount(ctx, "pr_1", analytics.AccountTarget{
		AccountID:  "acc_ig_1",
		Handle:     "creator_ig",
		Platform:   analytics.PlatformInstagram,
		MetaUserID: "ig_u1",
	}, 0)
	if err != nil {
		t.Fatalf("CaptureAccount(0) = %v", err)
	}
	if calls0 != 2 || len(snap0.MediaMetrics) != 0 {
		t.Fatalf("CaptureAccount(0): calls=%d media=%d, want calls=2 media=0", calls0, len(snap0.MediaMetrics))
	}

	// Non-zero media cap: 1 Me + 1 Account Insights + 1 ListMedia + 12 Media Insights = 15 calls.
	snap12, calls12, err := collector.CaptureAccount(ctx, "pr_1", analytics.AccountTarget{
		AccountID:  "acc_ig_1",
		Handle:     "creator_ig",
		Platform:   analytics.PlatformInstagram,
		MetaUserID: "ig_u1",
	}, 25)
	if err != nil {
		t.Fatalf("CaptureAccount(25) = %v", err)
	}
	if calls12 != 15 || len(snap12.MediaMetrics) != 12 {
		t.Fatalf("CaptureAccount(25): calls=%d media=%d, want calls=15 media=12", calls12, len(snap12.MediaMetrics))
	}
	if maxInflight := igReader.maxInflight.Load(); maxInflight > analytics.MaxMetaConcurrency {
		t.Fatalf("max concurrent IG calls = %d, want <= %d", maxInflight, analytics.MaxMetaConcurrency)
	}
}
