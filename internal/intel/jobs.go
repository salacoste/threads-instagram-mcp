package intel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
)

const defaultDiscoveryMediaLimit = 25

// AccountCredentials supplies the resolved platform account metadata needed to sync a watchlist.
type AccountCredentials struct {
	AccountID   string
	Platform    string
	MetaUserID  string
	AuthProfile string
	Handle      string
	Token       string
}

// SyncResolver resolves platform clients and account credentials for WatchlistSyncer
// without leaking Meta host literals outside internal/meta/** (R3).
type SyncResolver interface {
	ResolveIG(ctx context.Context, principalID, accountID string) (AccountCredentials, instagram.DiscoveryClient, error)
	ResolveThreads(ctx context.Context, principalID, accountID string) (AccountCredentials, threads.ThreadsAPI, error)
}

// WatchlistPollPayload is the JSON payload stored in jobs.Record for KindIntelWatchlistPoll.
type WatchlistPollPayload struct {
	PrincipalID string `json:"principal_id"`
	WatchlistID string `json:"watchlist_id"`
}

// SyncOutcome describes the result of syncing a single watchlist target.
type SyncOutcome struct {
	WatchlistID    string    `json:"watchlist_id"`
	Platform       string    `json:"platform"`
	TargetUsername string    `json:"target_username"`
	Status         string    `json:"status"` // "synced" | "deferred" | "error"
	SnapshotID     string    `json:"snapshot_id,omitempty"`
	FollowersCount int       `json:"followers_count,omitempty"`
	MediaCount     int       `json:"media_count,omitempty"`
	FallbackUsed   bool      `json:"fallback_used,omitempty"`
	Deferred       bool      `json:"deferred,omitempty"`
	DeferUntil     time.Time `json:"defer_until,omitempty"`
	DeferReason    string    `json:"defer_reason,omitempty"`
	ErrorCode      string    `json:"error_code,omitempty"`
	ErrorMessage   string    `json:"error_message,omitempty"`
	NextSyncAt     time.Time `json:"next_sync_at,omitempty"`
}

// WatchlistSyncer executes quota-guarded longitudinal polling for competitor watchlists.
type WatchlistSyncer struct {
	store    *Store
	resolver SyncResolver
	guard    *QuotaGuard
	enqueuer jobs.Enqueuer
	clk      clock.Clock
	sem      chan struct{}
}

// NewWatchlistSyncer constructs a WatchlistSyncer bounded to MaxConcurrentIntelJobs (2).
func NewWatchlistSyncer(
	st *Store,
	resolver SyncResolver,
	guard *QuotaGuard,
	enqueuer jobs.Enqueuer,
	clk clock.Clock,
) *WatchlistSyncer {
	if clk == nil {
		clk = clock.Real{}
	}
	return &WatchlistSyncer{
		store:    st,
		resolver: resolver,
		guard:    guard,
		enqueuer: enqueuer,
		clk:      clk,
		sem:      make(chan struct{}, MaxConcurrentIntelJobs),
	}
}

// WatchlistDedupeKey builds the deterministic multi-instance job deduplication key
// "intel:wl:<id>:<dueBucket>".
func WatchlistDedupeKey(watchlistID string, dueAt time.Time) string {
	bucket := dueAt.UTC().Format("20060102T15")
	return fmt.Sprintf("intel:wl:%s:%s", strings.TrimSpace(watchlistID), bucket)
}

// EnqueuePoll schedules a KindIntelWatchlistPoll job for wl at runAt with dedupe key.
func (s *WatchlistSyncer) EnqueuePoll(ctx context.Context, wl Watchlist, runAt time.Time) error {
	if s == nil || s.enqueuer == nil {
		return nil
	}
	if runAt.IsZero() {
		runAt = s.clk.Now().UTC()
	}
	payload, err := json.Marshal(WatchlistPollPayload{
		PrincipalID: wl.PrincipalID,
		WatchlistID: wl.ID,
	})
	if err != nil {
		return fmt.Errorf("intel: marshal watchlist poll payload: %w", err)
	}
	_, err = s.enqueuer.Enqueue(ctx, jobs.Job{
		Kind:        JobKindWatchlistPoll,
		PayloadJSON: payload,
		DedupeKey:   WatchlistDedupeKey(wl.ID, runAt),
	}, runAt.UTC())
	return err
}

// NewJobHandler returns a jobs.Handler for KindIntelWatchlistPoll that enforces
// MaxConcurrentIntelJobs = 2, defers via jobs.RescheduleAt on quota pressure,
// fast-fails terminal auth/profile errors to status='error' without retry loops,
// and re-enqueues the next cadence poll on success.
func (s *WatchlistSyncer) NewJobHandler() jobs.Handler {
	return func(ctx context.Context, rec jobs.Record) jobs.Result {
		var payload WatchlistPollPayload
		if err := json.Unmarshal(rec.PayloadJSON, &payload); err != nil {
			return jobs.Fail(fmt.Errorf("intel: decode watchlist poll payload: %w", err))
		}
		if strings.TrimSpace(payload.PrincipalID) == "" || strings.TrimSpace(payload.WatchlistID) == "" {
			return jobs.Fail(errors.New("intel: watchlist poll payload missing principal_id or watchlist_id"))
		}

		select {
		case s.sem <- struct{}{}:
			defer func() { <-s.sem }()
		case <-ctx.Done():
			return jobs.Retry(ctx.Err())
		}

		outcome, err := s.SyncOne(ctx, payload.PrincipalID, payload.WatchlistID)
		if outcome.Deferred {
			return jobs.RescheduleAt(outcome.DeferUntil, errors.New(outcome.DeferReason))
		}
		if err != nil {
			if isTerminalWatchlistErr(err) {
				// Watchlist has already been marked status='error'; stop polling it.
				return jobs.Done()
			}
			return jobs.Retry(err)
		}

		if s.enqueuer != nil && !outcome.NextSyncAt.IsZero() {
			wl, getErr := s.store.GetWatchlist(ctx, payload.PrincipalID, payload.WatchlistID)
			if getErr == nil && wl.Status == StatusActive {
				_ = s.EnqueuePoll(ctx, wl, outcome.NextSyncAt)
			}
		}
		return jobs.Done()
	}
}

// SyncOne executes one quota-guarded sync for a single principal-owned watchlist.
func (s *WatchlistSyncer) SyncOne(ctx context.Context, principalID, watchlistID string) (SyncOutcome, error) {
	if s == nil || s.store == nil || s.resolver == nil {
		return SyncOutcome{}, errs.New(errs.CodeUnavailable, "intel watchlist syncer is not configured")
	}
	wl, err := s.store.GetWatchlist(ctx, principalID, watchlistID)
	if err != nil {
		return SyncOutcome{}, err
	}

	out := SyncOutcome{
		WatchlistID:    wl.ID,
		Platform:       wl.Platform,
		TargetUsername: wl.TargetUsername,
	}

	switch wl.Platform {
	case PlatformInstagram:
		return s.syncInstagram(ctx, wl, out)
	case PlatformThreads:
		return s.syncThreads(ctx, wl, out)
	default:
		return out, errs.InvalidArgument("platform", fmt.Sprintf("unsupported platform %q", wl.Platform))
	}
}

// SyncBatch syncs multiple watchlists for principalID, isolating per-target errors
// so a failing or ig_login target never aborts sibling targets.
func (s *WatchlistSyncer) SyncBatch(ctx context.Context, principalID string, watchlistIDs []string) []SyncOutcome {
	outcomes := make([]SyncOutcome, 0, len(watchlistIDs))
	for _, id := range watchlistIDs {
		out, err := s.SyncOne(ctx, principalID, id)
		if err != nil && out.Status == "" {
			out.WatchlistID = id
			out.Status = StatusError
			if e, ok := errs.As(err); ok {
				out.ErrorCode = string(e.Code)
				out.ErrorMessage = e.Error()
			} else {
				out.ErrorCode = string(errs.CodeInternal)
				out.ErrorMessage = err.Error()
			}
		}
		outcomes = append(outcomes, out)
	}
	return outcomes
}

func (s *WatchlistSyncer) syncInstagram(ctx context.Context, wl Watchlist, out SyncOutcome) (SyncOutcome, error) {
	creds, dc, err := s.resolver.ResolveIG(ctx, wl.PrincipalID, wl.AccountID)
	if err != nil {
		return s.handleSyncError(ctx, wl, out, err)
	}
	if domain.AuthProfile(creds.AuthProfile) == domain.AuthIGLogin {
		profileErr := errs.New(
			errs.CodeUnsupportedProfile,
			"Instagram Business Discovery watchlists are not supported on ig_login accounts",
			errs.WithDetails{
				"watchlist_id": wl.ID,
				"account_id":   wl.AccountID,
				"auth_profile": creds.AuthProfile,
			},
			errs.WithHint("Connect an Instagram account via fb_login_page or unified auth profile to monitor Instagram competitors."),
		)
		return s.handleSyncError(ctx, wl, out, profileErr)
	}

	if s.guard != nil {
		dec, err := s.guard.CheckIG(ctx, wl.AccountID)
		if err != nil {
			return s.handleSyncError(ctx, wl, out, err)
		}
		if !dec.Allowed {
			out.Status = "deferred"
			out.Deferred = true
			out.DeferUntil = dec.DeferUntil
			out.DeferReason = dec.Reason
			return out, nil
		}
	}

	if dc == nil {
		return s.handleSyncError(ctx, wl, out, errs.New(errs.CodeUnavailable, "instagram discovery client is not available"))
	}
	res, err := dc.BusinessDiscovery(ctx, creds.MetaUserID, wl.TargetUsername, defaultDiscoveryMediaLimit, "")
	if err != nil {
		return s.handleSyncError(ctx, wl, out, err)
	}

	now := s.clk.Now().UTC()
	snap := buildIGSnapshot(wl, res, now)
	saved, err := s.store.InsertSnapshot(ctx, snap)
	if err != nil {
		return out, err
	}

	nextSync := now.Add(time.Duration(wl.CadenceHours) * time.Hour)
	if err := s.store.UpdateWatchlistSyncState(ctx, wl.PrincipalID, wl.ID, StatusActive, "", now, nextSync); err != nil {
		return out, err
	}

	out.Status = "synced"
	out.SnapshotID = saved.ID
	out.FollowersCount = saved.FollowersCount
	out.MediaCount = saved.MediaCount
	out.FallbackUsed = saved.FallbackUsed
	out.NextSyncAt = nextSync
	return out, nil
}

func (s *WatchlistSyncer) syncThreads(ctx context.Context, wl Watchlist, out SyncOutcome) (SyncOutcome, error) {
	creds, api, err := s.resolver.ResolveThreads(ctx, wl.PrincipalID, wl.AccountID)
	if err != nil {
		return s.handleSyncError(ctx, wl, out, err)
	}

	if s.guard != nil {
		dec, err := s.guard.CheckThreadsProfileLookup(ctx, wl.AccountID)
		if err != nil {
			return s.handleSyncError(ctx, wl, out, err)
		}
		if !dec.Allowed {
			out.Status = "deferred"
			out.Deferred = true
			out.DeferUntil = dec.DeferUntil
			out.DeferReason = dec.Reason
			return out, nil
		}
	}

	if api == nil {
		return s.handleSyncError(ctx, wl, out, errs.New(errs.CodeUnavailable, "threads client is not available"))
	}
	prof, err := api.ProfileLookup(ctx, creds.Token, wl.TargetUsername)
	if err != nil {
		return s.handleSyncError(ctx, wl, out, err)
	}

	var recent []threads.Post
	if page, postsErr := api.ProfilePosts(ctx, creds.Token, wl.TargetUsername, defaultDiscoveryMediaLimit, ""); postsErr == nil {
		recent = page.Posts
	}

	now := s.clk.Now().UTC()
	snap := buildThreadsSnapshot(wl, prof, recent, now)
	saved, err := s.store.InsertSnapshot(ctx, snap)
	if err != nil {
		return out, err
	}

	nextSync := now.Add(time.Duration(wl.CadenceHours) * time.Hour)
	if err := s.store.UpdateWatchlistSyncState(ctx, wl.PrincipalID, wl.ID, StatusActive, "", now, nextSync); err != nil {
		return out, err
	}

	out.Status = "synced"
	out.SnapshotID = saved.ID
	out.FollowersCount = saved.FollowersCount
	out.MediaCount = saved.MediaCount
	out.NextSyncAt = nextSync
	return out, nil
}

func (s *WatchlistSyncer) handleSyncError(ctx context.Context, wl Watchlist, out SyncOutcome, err error) (SyncOutcome, error) {
	out.Status = StatusError
	if e, ok := errs.As(err); ok {
		out.ErrorCode = string(e.Code)
		out.ErrorMessage = e.Error()
	} else {
		out.ErrorCode = string(errs.CodeInternal)
		out.ErrorMessage = err.Error()
	}

	if isTerminalWatchlistErr(err) {
		_ = s.store.UpdateWatchlistSyncState(ctx, wl.PrincipalID, wl.ID, StatusError, out.ErrorCode, wl.LastSyncedAt, wl.NextSyncAt)
	}
	return out, err
}

func isTerminalWatchlistErr(err error) bool {
	e, ok := errs.As(err)
	if !ok || e == nil {
		return false
	}
	return e.Code == errs.CodeReauthRequired ||
		e.Code == errs.CodeMissingScope ||
		e.Code == errs.CodeUnsupportedProfile
}

func buildIGSnapshot(wl Watchlist, res instagram.BusinessDiscoveryResult, now time.Time) Snapshot {
	posts := make([]RecentPost, 0, len(res.Media))
	formatMix := make(map[string]int)
	var (
		likesSum      int
		likesCount    int
		commentsSum   int
		commentsCount int
		likesHidden   bool
	)

	for _, m := range res.Media {
		rp := RecentPost{
			ID:               m.ID,
			MediaType:        m.MediaType,
			MediaProductType: m.MediaProductType,
			Caption:          m.Caption,
			Permalink:        m.Permalink,
			Timestamp:        m.Timestamp.UTC(),
			LikeCount:        m.LikeCount,
			CommentsCount:    m.CommentsCount,
		}
		posts = append(posts, rp)
		formatMix[normalizeFormat(m.MediaType, m.MediaProductType)]++
		if m.LikeCount == nil {
			likesHidden = true
		} else {
			likesSum += *m.LikeCount
			likesCount++
		}
		if m.CommentsCount != nil {
			commentsSum += *m.CommentsCount
			commentsCount++
		}
	}

	var avgLikes, avgComments float64
	if likesCount > 0 {
		avgLikes = float64(likesSum) / float64(likesCount)
	}
	if commentsCount > 0 {
		avgComments = float64(commentsSum) / float64(commentsCount)
	}

	return Snapshot{
		WatchlistID:    wl.ID,
		PrincipalID:    wl.PrincipalID,
		CapturedAt:     now,
		FollowersCount: res.FollowersCount,
		MediaCount:     res.MediaCount,
		Metrics: SnapshotMetrics{
			FollowsCount:       res.FollowsCount,
			AvgLikes:           avgLikes,
			AvgComments:        avgComments,
			PostsPerWeek:       computePostsPerWeekFromPosts(posts),
			FormatMix:          formatMix,
			PartialLikesHidden: likesHidden,
		},
		ProfileText: ProfileText{
			Username:          res.Username,
			Name:              res.Name,
			Biography:         res.Biography,
			Website:           res.Website,
			ProfilePictureURL: res.ProfilePictureURL,
		},
		RecentPosts:  posts,
		FallbackUsed: res.FallbackUsed,
	}
}

func buildThreadsSnapshot(wl Watchlist, prof threads.PublicProfile, recent []threads.Post, now time.Time) Snapshot {
	posts := make([]RecentPost, 0, len(recent))
	formatMix := make(map[string]int)
	for _, p := range recent {
		ts := parseTime(p.Timestamp)
		posts = append(posts, RecentPost{
			ID:               p.ID,
			MediaType:        p.MediaType,
			MediaProductType: p.MediaProductType,
			Caption:          p.Text,
			Permalink:        p.Permalink,
			Timestamp:        ts,
		})
		formatMix[normalizeFormat(p.MediaType, p.MediaProductType)]++
	}

	return Snapshot{
		WatchlistID:    wl.ID,
		PrincipalID:    wl.PrincipalID,
		CapturedAt:     now,
		FollowersCount: prof.FollowerCount,
		MediaCount:     len(recent),
		Metrics: SnapshotMetrics{
			Likes7d:      prof.LikesCount,
			Replies7d:    prof.RepliesCount,
			Reposts7d:    prof.RepostsCount,
			Quotes7d:     prof.QuotesCount,
			Views7d:      prof.ViewsCount,
			PostsPerWeek: computePostsPerWeekFromPosts(posts),
			FormatMix:    formatMix,
		},
		ProfileText: ProfileText{
			Username:          prof.Username,
			Name:              prof.Name,
			Biography:         prof.Biography,
			ProfilePictureURL: prof.ProfilePictureURL,
		},
		RecentPosts: posts,
	}
}

func normalizeFormat(mediaType, mediaProductType string) string {
	prod := strings.ToUpper(strings.TrimSpace(mediaProductType))
	mt := strings.ToUpper(strings.TrimSpace(mediaType))
	if prod == "REELS" || prod == "REEL" {
		return "REELS"
	}
	switch mt {
	case "REEL", "REELS":
		return "REELS"
	case "CAROUSEL", "CAROUSEL_ALBUM":
		return "CAROUSEL"
	case "IMAGE", "PHOTO":
		return "IMAGE"
	case "VIDEO":
		return "VIDEO"
	case "TEXT", "TEXT_POST":
		return "TEXT"
	case "":
		return "OTHER"
	default:
		return mt
	}
}
