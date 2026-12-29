package analytics

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
)

var (
	threadsProfileSnapshotMetrics = []string{
		"views", "likes", "replies", "reposts", "quotes", "clicks", "followers_count",
	}
	threadsPostSnapshotMetrics = []string{
		"views", "likes", "replies", "reposts", "quotes", "shares",
	}
)

// ThreadsReader is the minimal read-only Threads API seam required by Collector.
// It performs zero Meta writes and is 100% compatible with --readonly.
type ThreadsReader interface {
	Me(ctx context.Context) (threads.Profile, error)
	UserInsights(ctx context.Context, userID string, opts threads.UserInsightsOptions) ([]threads.InsightMetric, error)
	ListPosts(ctx context.Context, userID string, opts threads.ListPostsOptions) (threads.PostPage, error)
	MediaInsights(ctx context.Context, postID string, metrics []string) ([]threads.InsightMetric, error)
}

// InstagramReader is the minimal read-only Instagram API seam required by Collector.
// It performs zero Meta writes and is 100% compatible with --readonly.
type InstagramReader interface {
	Me(ctx context.Context) (instagram.Me, error)
	ListMedia(ctx context.Context, limit int, after string) (instagram.Page[instagram.Media], error)
	GetInsights(ctx context.Context, igUserID string, req instagram.InsightsRequest) (instagram.Insights, error)
}

// ClientResolver resolves read-only platform readers for a given principal and account.
type ClientResolver interface {
	ThreadsReader(ctx context.Context, principalID string, acct AccountTarget) (ThreadsReader, error)
	InstagramReader(ctx context.Context, principalID string, acct AccountTarget) (InstagramReader, error)
}

// Collector captures longitudinal analytics snapshots for Threads and Instagram accounts
// using strictly read-only Meta API calls with bounded concurrency (<= 4) and media sample cap (<= 50).
type Collector struct {
	store          *Store
	resolver       ClientResolver
	clk            clock.Clock
	idg            idgen.IDGen
	maxConcurrency int
}

// NewCollector constructs a Collector. store may be nil when callers only want an in-memory snapshot.
func NewCollector(store *Store, resolver ClientResolver, clk clock.Clock, idg idgen.IDGen) *Collector {
	if clk == nil {
		clk = clock.Real{}
	}
	if idg == nil {
		idg = idgen.NewULID(clk, nil)
	}
	return &Collector{
		store:          store,
		resolver:       resolver,
		clk:            clk,
		idg:            idg,
		maxConcurrency: MaxMetaConcurrency,
	}
}

// NormalizeRecentMediaCap clamps includeRecentMedia to [0, MaxRecentMedia].
// A negative value selects DefaultRecentMedia (25); values > 50 are capped at 50; 0 disables media fetches.
func NormalizeRecentMediaCap(includeRecentMedia int) int {
	if includeRecentMedia < 0 {
		return DefaultRecentMedia
	}
	if includeRecentMedia > MaxRecentMedia {
		return MaxRecentMedia
	}
	return includeRecentMedia
}

// CaptureAccount fetches a read-only analytics snapshot for acct, persists it if Store is configured,
// and returns the captured Snapshot along with the exact number of Meta API calls made.
func (c *Collector) CaptureAccount(
	ctx context.Context,
	principalID string,
	acct AccountTarget,
	includeRecentMedia int,
) (Snapshot, int, error) {
	if c == nil || c.resolver == nil {
		return Snapshot{}, 0, errs.New(errs.CodeUnavailable, "analytics collector is not configured")
	}
	principalID = strings.TrimSpace(principalID)
	if principalID == "" {
		return Snapshot{}, 0, errs.InvalidArgument("principal_id", "principal_id is required")
	}
	if strings.TrimSpace(acct.AccountID) == "" {
		return Snapshot{}, 0, errs.InvalidArgument("account_id", "account_id is required")
	}
	platform := strings.ToLower(strings.TrimSpace(acct.Platform))
	if !isValidPlatform(platform) {
		return Snapshot{}, 0, errs.InvalidArgument("platform", fmt.Sprintf("unsupported platform %q", acct.Platform))
	}

	mediaCap := NormalizeRecentMediaCap(includeRecentMedia)
	now := c.clk.Now().UTC()

	var (
		snap     Snapshot
		apiCalls int
		err      error
	)

	switch platform {
	case PlatformThreads:
		snap, apiCalls, err = c.captureThreads(ctx, principalID, acct, mediaCap, now)
	case PlatformInstagram:
		snap, apiCalls, err = c.captureInstagram(ctx, principalID, acct, mediaCap, now)
	}
	if err != nil {
		return Snapshot{}, apiCalls, err
	}

	snap.ID = c.idg.New("snap")
	snap.PrincipalID = principalID
	snap.AccountID = acct.AccountID
	snap.Platform = platform
	snap.CapturedAt = now

	if c.store != nil {
		if err := c.store.Insert(ctx, snap); err != nil {
			return Snapshot{}, apiCalls, err
		}
	}
	return snap, apiCalls, nil
}

func (c *Collector) captureThreads(
	ctx context.Context,
	principalID string,
	acct AccountTarget,
	mediaCap int,
	now time.Time,
) (Snapshot, int, error) {
	reader, err := c.resolver.ThreadsReader(ctx, principalID, acct)
	if err != nil {
		return Snapshot{}, 0, err
	}

	var apiCalls atomic.Int64
	since := now.AddDate(0, 0, -7)

	// 1. User-level insights (followers_count + 7d views/interactions).
	apiCalls.Add(1)
	userMetrics, err := reader.UserInsights(ctx, acct.MetaUserID, threads.UserInsightsOptions{
		Metrics: threadsProfileSnapshotMetrics,
		Since:   since,
		Until:   now,
	})
	if err != nil {
		return Snapshot{}, int(apiCalls.Load()), err
	}

	periodMetrics := make(map[string]int, len(userMetrics))
	followersCount := 0
	for _, m := range userMetrics {
		val := sumThreadsMetric(m)
		if m.Name == "followers_count" {
			followersCount = val
		}
		periodMetrics[m.Name] = val
	}

	snap := Snapshot{
		FollowersCount: followersCount,
		PeriodMetrics:  periodMetrics,
		MediaMetrics:   []MediaMetric{},
	}

	if mediaCap == 0 {
		return snap, int(apiCalls.Load()), nil
	}

	// 2. Recent posts list.
	apiCalls.Add(1)
	page, err := reader.ListPosts(ctx, acct.MetaUserID, threads.ListPostsOptions{
		Limit: mediaCap,
	})
	if err != nil {
		return Snapshot{}, int(apiCalls.Load()), err
	}

	posts := page.Posts
	if len(posts) > mediaCap {
		posts = posts[:mediaCap]
	}
	snap.MediaCount = len(posts)
	if len(posts) == 0 {
		return snap, int(apiCalls.Load()), nil
	}

	// 3. Bounded parallel per-post insights fetch (<= 4 concurrent).
	mediaMetrics := make([]MediaMetric, len(posts))
	sem := make(chan struct{}, c.concurrencyLimit())
	var wg sync.WaitGroup

	for i, p := range posts {
		mediaMetrics[i] = MediaMetric{
			ID:               p.ID,
			Platform:         PlatformThreads,
			MediaType:        p.MediaType,
			MediaProductType: p.MediaProductType,
			Caption:          p.Text,
			Permalink:        p.Permalink,
			Timestamp:        parseMetaTimestamp(p.Timestamp),
		}

		if ctx.Err() != nil {
			break
		}

		wg.Add(1)
		sem <- struct{}{}
		go func(idx int, postID string) {
			defer wg.Done()
			defer func() { <-sem }()

			if ctx.Err() != nil {
				return
			}
			apiCalls.Add(1)
			ms, mErr := reader.MediaInsights(ctx, postID, threadsPostSnapshotMetrics)
			if mErr != nil {
				// Non-fatal per-post degradation: retain the post metadata with zeroed insights.
				return
			}
			mm := mediaMetrics[idx]
			for _, m := range ms {
				v := sumThreadsMetric(m)
				switch m.Name {
				case "views":
					mm.Views = v
				case "likes":
					mm.Likes = v
				case "replies":
					mm.Replies = v
				case "reposts":
					mm.Reposts = v
				case "quotes":
					mm.Quotes = v
				case "shares":
					mm.Shares = v
				}
			}
			mm.TotalInteractions = mm.Likes + mm.Replies + mm.Reposts + mm.Quotes + mm.Shares
			mediaMetrics[idx] = mm
		}(i, p.ID)
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return Snapshot{}, int(apiCalls.Load()), err
	}

	snap.MediaMetrics = mediaMetrics
	return snap, int(apiCalls.Load()), nil
}

func (c *Collector) captureInstagram(
	ctx context.Context,
	principalID string,
	acct AccountTarget,
	mediaCap int,
	now time.Time,
) (Snapshot, int, error) {
	reader, err := c.resolver.InstagramReader(ctx, principalID, acct)
	if err != nil {
		return Snapshot{}, 0, err
	}

	var apiCalls atomic.Int64

	// 1. Profile summary (followers_count, media_count).
	apiCalls.Add(1)
	me, err := reader.Me(ctx)
	if err != nil {
		return Snapshot{}, int(apiCalls.Load()), err
	}

	igUserID := strings.TrimSpace(acct.MetaUserID)
	if igUserID == "" {
		igUserID = me.ID
	}

	// 2. Account-level 7-day period metrics.
	since := now.AddDate(0, 0, -7)
	apiCalls.Add(1)
	acctInsights, err := reader.GetInsights(ctx, igUserID, instagram.InsightsRequest{
		Metrics: instagram.DefaultAccountMetrics,
		Since:   since,
		Until:   now,
	})
	if err != nil {
		return Snapshot{}, int(apiCalls.Load()), err
	}

	periodMetrics := make(map[string]int, len(acctInsights.Values))
	for _, m := range acctInsights.Values {
		periodMetrics[m.Metric] = sumIGMetric(m)
	}

	snap := Snapshot{
		FollowersCount: me.FollowersCount,
		MediaCount:     me.MediaCount,
		PeriodMetrics:  periodMetrics,
		MediaMetrics:   []MediaMetric{},
	}

	if mediaCap == 0 {
		return snap, int(apiCalls.Load()), nil
	}

	// 3. Recent media list.
	apiCalls.Add(1)
	page, err := reader.ListMedia(ctx, mediaCap, "")
	if err != nil {
		return Snapshot{}, int(apiCalls.Load()), err
	}

	items := page.Items
	if len(items) > mediaCap {
		items = items[:mediaCap]
	}
	if len(items) == 0 {
		return snap, int(apiCalls.Load()), nil
	}

	// 4. Bounded parallel per-media insights fetch (<= 4 concurrent).
	mediaMetrics := make([]MediaMetric, len(items))
	sem := make(chan struct{}, c.concurrencyLimit())
	var wg sync.WaitGroup

	for i, item := range items {
		mediaMetrics[i] = MediaMetric{
			ID:               item.ID,
			Platform:         PlatformInstagram,
			MediaType:        item.MediaType,
			MediaProductType: item.MediaProductType,
			Caption:          item.Caption,
			Permalink:        item.Permalink,
			Timestamp:        item.Timestamp.UTC(),
		}

		if ctx.Err() != nil {
			break
		}

		wg.Add(1)
		sem <- struct{}{}
		go func(idx int, mediaID string) {
			defer wg.Done()
			defer func() { <-sem }()

			if ctx.Err() != nil {
				return
			}
			apiCalls.Add(1)
			ins, mErr := reader.GetInsights(ctx, igUserID, instagram.InsightsRequest{
				MediaID: mediaID,
				Metrics: instagram.DefaultMediaMetrics,
			})
			if mErr != nil {
				// Non-fatal per-media degradation: retain media metadata with zeroed insights.
				return
			}
			mm := mediaMetrics[idx]
			for _, m := range ins.Values {
				v := sumIGMetric(m)
				switch m.Metric {
				case "reach":
					mm.Reach = v
				case "views":
					mm.Views = v
				case "likes":
					mm.Likes = v
				case "comments":
					mm.Comments = v
				case "shares":
					mm.Shares = v
				case "saved":
					mm.Saved = v
				case "total_interactions":
					mm.TotalInteractions = v
				}
			}
			if mm.TotalInteractions == 0 {
				mm.TotalInteractions = mm.Likes + mm.Comments + mm.Shares + mm.Saved
			}
			mediaMetrics[idx] = mm
		}(i, item.ID)
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return Snapshot{}, int(apiCalls.Load()), err
	}

	snap.MediaMetrics = mediaMetrics
	return snap, int(apiCalls.Load()), nil
}

func (c *Collector) concurrencyLimit() int {
	if c.maxConcurrency <= 0 || c.maxConcurrency > MaxMetaConcurrency {
		return MaxMetaConcurrency
	}
	return c.maxConcurrency
}

func sumThreadsMetric(m threads.InsightMetric) int {
	if v, ok := m.IntValue(); ok {
		return v
	}
	total := 0
	for _, iv := range m.Values {
		switch n := iv.Value.(type) {
		case float64:
			total += int(n)
		case int:
			total += n
		case int64:
			total += int(n)
		}
	}
	return total
}

func sumIGMetric(m instagram.InsightMetric) int {
	if m.Value != nil {
		return *m.Value
	}
	total := 0
	for _, pt := range m.Series {
		total += pt.Value
	}
	return total
}

func parseMetaTimestamp(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05-0700",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}
