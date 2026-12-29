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
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	// IntelHashtagReserveFloor is the minimum rolling 7-day IG hashtag slots always reserved
	// for interactive calls; background/auto radar polls MUST defer when remaining <= 5 (NFR-35-1).
	IntelHashtagReserveFloor = 5

	// ThreadsKeywordSearchLimit is Threads' rolling 24h keyword_search quota.
	ThreadsKeywordSearchLimit = 2200

	// ThreadsKeywordSearchDeferPct is the 70% non-starvation cap (1,540/2,200) for radar polls.
	ThreadsKeywordSearchDeferPct = 70

	// ThreadsKeywordSearchDeferDelay is how long Threads radar polls defer when >= 70% used.
	ThreadsKeywordSearchDeferDelay = time.Hour

	// JobKindIntelTrendRadar is the background job kind for scheduled trend radar polls.
	JobKindIntelTrendRadar = jobs.KindIntelTrendRadar

	defaultRadarMediaLimit = 25
)

// KeywordSearchCounter returns the rolling 24h Threads keyword_search count for accountID.
type KeywordSearchCounter func(ctx context.Context, accountID string, since time.Time) (int, error)

// TrendRadarPollPayload is the JSON payload stored in jobs.Record for JobKindIntelTrendRadar.
type TrendRadarPollPayload struct {
	PrincipalID string `json:"principal_id"`
	RadarID     string `json:"radar_id"`
}

// RadarPollOutcome describes the result of polling a single TrendRadar.
type RadarPollOutcome struct {
	RadarID       string              `json:"radar_id"`
	Platform      string              `json:"platform"`
	Kind          string              `json:"kind"`
	Query         string              `json:"query"`
	Status        string              `json:"status"` // "polled" | "deferred" | "error"
	ItemCount     int                 `json:"item_count,omitempty"`
	CachedHashtag bool                `json:"cached_hashtag,omitempty"`
	Deferred      bool                `json:"deferred,omitempty"`
	DeferUntil    time.Time           `json:"defer_until,omitempty"`
	DeferReason   string              `json:"defer_reason,omitempty"`
	ErrorCode     string              `json:"error_code,omitempty"`
	ErrorMessage  string              `json:"error_message,omitempty"`
	Summary       *RadarReportSummary `json:"summary,omitempty"`
}

// TrendRadarPoller executes budget-smart background and on-demand polls for trend radars.
type TrendRadarPoller struct {
	store         *Store
	resolver      SyncResolver
	hashtagBudget *store.HashtagBudgetStore
	guard         *QuotaGuard
	enqueuer      jobs.Enqueuer
	clk           clock.Clock
	kwCounter     KeywordSearchCounter
	sem           chan struct{}
}

// NewTrendRadarPoller constructs a TrendRadarPoller bounded to MaxConcurrentIntelJobs.
func NewTrendRadarPoller(
	st *Store,
	resolver SyncResolver,
	hashtagBudget *store.HashtagBudgetStore,
	guard *QuotaGuard,
	enqueuer jobs.Enqueuer,
	clk clock.Clock,
) *TrendRadarPoller {
	if clk == nil {
		clk = clock.Real{}
	}
	if hashtagBudget == nil && st != nil && st.db != nil {
		hashtagBudget = store.NewHashtagBudgetStore(st.db)
	}
	return &TrendRadarPoller{
		store:         st,
		resolver:      resolver,
		hashtagBudget: hashtagBudget,
		guard:         guard,
		enqueuer:      enqueuer,
		clk:           clk,
		sem:           make(chan struct{}, MaxConcurrentIntelJobs),
	}
}

// WithKeywordSearchCounter overrides rolling 24h Threads keyword_search counting (useful in tests).
func (p *TrendRadarPoller) WithKeywordSearchCounter(fn KeywordSearchCounter) *TrendRadarPoller {
	p.kwCounter = fn
	return p
}

// RadarDedupeKey builds the deterministic multi-instance job deduplication key.
func RadarDedupeKey(radarID string, dueAt time.Time) string {
	bucket := dueAt.UTC().Format("20060102T15")
	return fmt.Sprintf("intel:radar:%s:%s", strings.TrimSpace(radarID), bucket)
}

// EnqueuePoll schedules a JobKindIntelTrendRadar job for r at runAt.
func (p *TrendRadarPoller) EnqueuePoll(ctx context.Context, r TrendRadar, runAt time.Time) error {
	if p == nil || p.enqueuer == nil {
		return nil
	}
	if runAt.IsZero() {
		runAt = p.clk.Now().UTC()
	}
	payload, err := json.Marshal(TrendRadarPollPayload{
		PrincipalID: r.PrincipalID,
		RadarID:     r.ID,
	})
	if err != nil {
		return fmt.Errorf("intel: marshal trend radar poll payload: %w", err)
	}
	_, err = p.enqueuer.Enqueue(ctx, jobs.Job{
		Kind:        JobKindIntelTrendRadar,
		PayloadJSON: payload,
		DedupeKey:   RadarDedupeKey(r.ID, runAt),
	}, runAt.UTC())
	return err
}

// NewJobHandler returns a jobs.Handler for JobKindIntelTrendRadar enforcing
// IG hashtag reserve floor (remaining > 5) and Threads keyword_search 70% cap (1,540/2,200).
func (p *TrendRadarPoller) NewJobHandler() jobs.Handler {
	return func(ctx context.Context, rec jobs.Record) jobs.Result {
		var payload TrendRadarPollPayload
		if err := json.Unmarshal(rec.PayloadJSON, &payload); err != nil {
			return jobs.Fail(fmt.Errorf("intel: decode trend radar poll payload: %w", err))
		}
		if strings.TrimSpace(payload.PrincipalID) == "" || strings.TrimSpace(payload.RadarID) == "" {
			return jobs.Fail(errors.New("intel: trend radar poll payload missing principal_id or radar_id"))
		}

		select {
		case p.sem <- struct{}{}:
			defer func() { <-p.sem }()
		case <-ctx.Done():
			return jobs.Retry(ctx.Err())
		}

		outcome, err := p.PollOne(ctx, payload.PrincipalID, payload.RadarID)
		if outcome.Deferred {
			return jobs.RescheduleAt(outcome.DeferUntil, errors.New(outcome.DeferReason))
		}
		if err != nil {
			if isTerminalWatchlistErr(err) {
				return jobs.Done()
			}
			return jobs.Retry(err)
		}

		if p.enqueuer != nil {
			r, getErr := p.store.GetRadar(ctx, payload.PrincipalID, payload.RadarID)
			if getErr == nil && r.Status == StatusActive {
				nextRun := p.clk.Now().UTC().Add(time.Duration(r.PollIntervalHours) * time.Hour)
				_ = p.EnqueuePoll(ctx, r, nextRun)
			}
		}
		return jobs.Done()
	}
}

// PollOne executes a single budget-smart poll for a principal-owned TrendRadar.
func (p *TrendRadarPoller) PollOne(ctx context.Context, principalID, radarID string) (RadarPollOutcome, error) {
	if p == nil || p.store == nil || p.resolver == nil {
		return RadarPollOutcome{}, errs.New(errs.CodeUnavailable, "intel trend radar poller is not configured")
	}
	r, err := p.store.GetRadar(ctx, principalID, radarID)
	if err != nil {
		return RadarPollOutcome{}, err
	}

	out := RadarPollOutcome{
		RadarID:  r.ID,
		Platform: r.Platform,
		Kind:     r.Kind,
		Query:    r.Query,
	}

	switch r.Kind {
	case RadarKindIGHashtag:
		return p.pollIGHashtag(ctx, r, out)
	case RadarKindThreadsKeyword:
		return p.pollThreadsKeyword(ctx, r, out)
	default:
		return out, errs.InvalidArgument("kind", fmt.Sprintf("unsupported radar kind %q", r.Kind))
	}
}

func (p *TrendRadarPoller) pollIGHashtag(ctx context.Context, r TrendRadar, out RadarPollOutcome) (RadarPollOutcome, error) {
	creds, dc, err := p.resolver.ResolveIG(ctx, r.PrincipalID, r.AccountID)
	if err != nil {
		return radarErrorOutcome(out, err), err
	}
	if domain.AuthProfile(creds.AuthProfile) == domain.AuthIGLogin {
		profileErr := errs.New(
			errs.CodeUnsupportedProfile,
			"Instagram hashtag trend radars are not supported on ig_login accounts",
			errs.WithDetails{"radar_id": r.ID, "account_id": r.AccountID, "auth_profile": creds.AuthProfile},
			errs.WithHint("Connect an Instagram account via fb_login_page or unified auth profile."),
		)
		return radarErrorOutcome(out, profileErr), profileErr
	}

	// Check IG BUC/breaker headroom before issuing Meta calls.
	if p.guard != nil {
		dec, err := p.guard.CheckIG(ctx, r.AccountID)
		if err != nil {
			return radarErrorOutcome(out, err), err
		}
		if !dec.Allowed {
			out.Status = "deferred"
			out.Deferred = true
			out.DeferUntil = dec.DeferUntil
			out.DeferReason = dec.Reason
			return out, nil
		}
	}

	now := p.clk.Now().UTC()
	hashtagID := strings.TrimSpace(r.ResolvedHashtagID)
	resolvedAt := r.ResolvedHashtagAt

	if hashtagID != "" {
		// Re-polling a cached resolved_hashtag_id consumes 0 slots in HashtagBudgetStore!
		out.CachedHashtag = true
	} else {
		// Uncached hashtag: check reserve floor BEFORE calling Meta or HashtagBudgetStore.LookupOrReserve.
		if p.hashtagBudget != nil {
			st, err := p.hashtagBudget.BudgetStatus(ctx, r.PrincipalID, r.AccountID, now)
			if err != nil {
				return radarErrorOutcome(out, err), err
			}
			if st.Remaining <= IntelHashtagReserveFloor {
				deferUntil := st.ResetsAt
				if deferUntil.IsZero() {
					deferUntil = now.Add(time.Hour)
				}
				out.Status = "deferred"
				out.Deferred = true
				out.DeferUntil = deferUntil.UTC()
				out.DeferReason = fmt.Sprintf("ig_hashtag_reserve_floor:remaining=%d<=%d", st.Remaining, IntelHashtagReserveFloor)
				return out, nil
			}
		}

		if dc == nil {
			err := errs.New(errs.CodeUnavailable, "instagram discovery client is not available")
			return radarErrorOutcome(out, err), err
		}

		if p.hashtagBudget != nil {
			res, err := p.hashtagBudget.LookupOrReserve(ctx, r.PrincipalID, r.AccountID, r.Query, now, func(callCtx context.Context) (string, error) {
				sr, err := dc.SearchHashtag(callCtx, creds.MetaUserID, r.Query)
				if err != nil {
					return "", err
				}
				return sr.ID, nil
			})
			if err != nil {
				return radarErrorOutcome(out, err), err
			}
			hashtagID = res.HashtagID
			out.CachedHashtag = res.Cached
			resolvedAt = now
		} else {
			sr, err := dc.SearchHashtag(ctx, creds.MetaUserID, r.Query)
			if err != nil {
				return radarErrorOutcome(out, err), err
			}
			hashtagID = sr.ID
			resolvedAt = now
		}
	}

	if dc == nil {
		err := errs.New(errs.CodeUnavailable, "instagram discovery client is not available")
		return radarErrorOutcome(out, err), err
	}

	mediaKind := "top"
	if r.SearchMode == RadarSearchModeRecent {
		mediaKind = "recent"
	}
	page, err := dc.GetHashtagMedia(ctx, creds.MetaUserID, hashtagID, mediaKind, defaultRadarMediaLimit, "")
	if err != nil {
		return radarErrorOutcome(out, err), err
	}

	items := make([]RadarPostItem, 0, len(page.Items))
	for _, m := range page.Items {
		items = append(items, RadarPostItem{
			ID:               m.ID,
			Platform:         PlatformInstagram,
			MediaType:        m.MediaType,
			MediaProductType: m.MediaProductType,
			Caption:          m.Caption,
			Permalink:        m.Permalink,
			Timestamp:        m.Timestamp.UTC(),
			LikeCount:        m.LikeCount,
			CommentsCount:    m.CommentsCount,
			SourceMode:       r.SearchMode,
		})
	}

	summary := AnalyzeRadarItems(r, items, creds.Handle, 0)
	if err := p.store.SaveRadarPollResult(ctx, r.PrincipalID, r.ID, hashtagID, resolvedAt, now, &summary, items); err != nil {
		return radarErrorOutcome(out, err), err
	}

	out.Status = "polled"
	out.ItemCount = len(items)
	out.Summary = &summary
	return out, nil
}

func (p *TrendRadarPoller) pollThreadsKeyword(ctx context.Context, r TrendRadar, out RadarPollOutcome) (RadarPollOutcome, error) {
	creds, api, err := p.resolver.ResolveThreads(ctx, r.PrincipalID, r.AccountID)
	if err != nil {
		return radarErrorOutcome(out, err), err
	}

	now := p.clk.Now().UTC()
	used, err := p.countThreadsKeywordSearch(ctx, r.AccountID, now)
	if err != nil {
		return radarErrorOutcome(out, err), err
	}
	threshold := (ThreadsKeywordSearchLimit * ThreadsKeywordSearchDeferPct) / 100 // 1540
	if used >= threshold {
		out.Status = "deferred"
		out.Deferred = true
		out.DeferUntil = now.Add(ThreadsKeywordSearchDeferDelay)
		out.DeferReason = fmt.Sprintf("threads_keyword_search_headroom:%d/%d", used, ThreadsKeywordSearchLimit)
		return out, nil
	}

	if api == nil {
		err := errs.New(errs.CodeUnavailable, "threads client is not available")
		return radarErrorOutcome(out, err), err
	}

	searchType := "TOP"
	if r.SearchMode == RadarSearchModeRecent {
		searchType = "RECENT"
	}
	page, err := api.KeywordSearch(ctx, creds.Token, threads.SearchOptions{
		Query:      r.Query,
		SearchType: searchType,
		SearchMode: "KEYWORD",
		Limit:      defaultRadarMediaLimit,
	})
	if err != nil {
		return radarErrorOutcome(out, err), err
	}

	items := make([]RadarPostItem, 0, len(page.Posts))
	for _, post := range page.Posts {
		items = append(items, RadarPostItem{
			ID:               post.ID,
			Platform:         PlatformThreads,
			MediaType:        post.MediaType,
			MediaProductType: post.MediaProductType,
			Caption:          post.Text,
			Permalink:        post.Permalink,
			Username:         post.Username,
			Timestamp:        parseTime(post.Timestamp),
			SourceMode:       r.SearchMode,
		})
	}

	summary := AnalyzeRadarItems(r, items, creds.Handle, 0)
	if err := p.store.SaveRadarPollResult(ctx, r.PrincipalID, r.ID, "", time.Time{}, now, &summary, items); err != nil {
		return radarErrorOutcome(out, err), err
	}

	out.Status = "polled"
	out.ItemCount = len(items)
	out.Summary = &summary
	return out, nil
}

func (p *TrendRadarPoller) countThreadsKeywordSearch(ctx context.Context, accountID string, now time.Time) (int, error) {
	since := now.UTC().Add(-24 * time.Hour)
	if p.kwCounter != nil {
		return p.kwCounter(ctx, accountID, since)
	}
	if p.store == nil || p.store.db == nil || p.store.db.SQL() == nil {
		return 0, nil
	}
	var count int
	err := p.store.db.SQL().QueryRowContext(ctx, `
SELECT COUNT(*)
FROM quota_ledger
WHERE account_id = ?
  AND bucket = ?
  AND state IN ('reserved', 'committed')
  AND at > ?`,
		accountID, string(domain.BucketKeywordSearch), formatTime(since),
	).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("intel: count threads keyword_search usage: %w", err)
	}
	return count, nil
}

func radarErrorOutcome(out RadarPollOutcome, err error) RadarPollOutcome {
	out.Status = StatusError
	if e, ok := errs.As(err); ok {
		out.ErrorCode = string(e.Code)
		out.ErrorMessage = e.Error()
	} else {
		out.ErrorCode = string(errs.CodeInternal)
		out.ErrorMessage = err.Error()
	}
	return out
}
