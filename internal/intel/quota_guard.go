package intel

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const defaultUsageObservationTTL = time.Hour

// UsageObservation records the peak percentage seen in Meta's
// X-Business-Use-Case-Usage or X-App-Usage response headers.
type UsageObservation struct {
	MaxPct     int
	CallCount  int
	TotalCPU   int
	TotalTime  int
	ObservedAt time.Time
}

// UsageTracker stores per-account Meta BUC/App-Usage header telemetry in memory.
type UsageTracker struct {
	mu          sync.RWMutex
	byAccount   map[string]UsageObservation
	ttl         time.Duration
}

// NewUsageTracker constructs a thread-safe per-account Meta usage header tracker.
func NewUsageTracker(ttl time.Duration) *UsageTracker {
	if ttl <= 0 {
		ttl = defaultUsageObservationTTL
	}
	return &UsageTracker{
		byAccount: make(map[string]UsageObservation),
		ttl:       ttl,
	}
}

// RecordHeaders parses X-Business-Use-Case-Usage and X-App-Usage from h and stores
// the peak usage percentage for accountID.
func (t *UsageTracker) RecordHeaders(accountID string, h http.Header, now time.Time) (UsageObservation, bool) {
	if t == nil || strings.TrimSpace(accountID) == "" || len(h) == 0 {
		return UsageObservation{}, false
	}
	obs, ok := ParseMetaUsageHeaders(h, now)
	if !ok {
		return UsageObservation{}, false
	}
	t.RecordObservation(accountID, obs)
	return obs, true
}

// RecordObservation records an explicit usage observation for accountID.
func (t *UsageTracker) RecordObservation(accountID string, obs UsageObservation) {
	if t == nil || strings.TrimSpace(accountID) == "" {
		return
	}
	if obs.MaxPct == 0 {
		obs.MaxPct = maxInt3(obs.CallCount, obs.TotalCPU, obs.TotalTime)
	}
	t.mu.Lock()
	t.byAccount[strings.TrimSpace(accountID)] = obs
	t.mu.Unlock()
}

// MaxPct returns the latest non-expired peak usage percentage for accountID (0 if none).
func (t *UsageTracker) MaxPct(accountID string, now time.Time) int {
	if t == nil || strings.TrimSpace(accountID) == "" {
		return 0
	}
	t.mu.RLock()
	obs, ok := t.byAccount[strings.TrimSpace(accountID)]
	t.mu.RUnlock()
	if !ok {
		return 0
	}
	if !now.IsZero() && !obs.ObservedAt.IsZero() && now.Sub(obs.ObservedAt) > t.ttl {
		return 0
	}
	return obs.MaxPct
}

type usageTuple struct {
	CallCount    int `json:"call_count"`
	TotalCPUTime int `json:"total_cputime"`
	TotalTime    int `json:"total_time"`
}

// ParseMetaUsageHeaders parses Meta's X-App-Usage and X-Business-Use-Case-Usage JSON headers
// and returns the maximum utilization percentage across all entries.
func ParseMetaUsageHeaders(h http.Header, now time.Time) (UsageObservation, bool) {
	var (
		best UsageObservation
		seen bool
	)
	if raw := strings.TrimSpace(h.Get("X-App-Usage")); raw != "" {
		var u usageTuple
		if err := json.Unmarshal([]byte(raw), &u); err == nil {
			mergeUsage(&best, u)
			seen = true
		}
	}
	if raw := strings.TrimSpace(h.Get("X-Business-Use-Case-Usage")); raw != "" {
		var buc map[string][]usageTuple
		if err := json.Unmarshal([]byte(raw), &buc); err == nil {
			for _, entries := range buc {
				for _, u := range entries {
					mergeUsage(&best, u)
					seen = true
				}
			}
		}
	}
	if !seen {
		return UsageObservation{}, false
	}
	best.MaxPct = maxInt3(best.CallCount, best.TotalCPU, best.TotalTime)
	best.ObservedAt = now.UTC()
	return best, true
}

func mergeUsage(dst *UsageObservation, u usageTuple) {
	if u.CallCount > dst.CallCount {
		dst.CallCount = u.CallCount
	}
	if u.TotalCPUTime > dst.TotalCPU {
		dst.TotalCPU = u.TotalCPUTime
	}
	if u.TotalTime > dst.TotalTime {
		dst.TotalTime = u.TotalTime
	}
}

func maxInt3(a, b, c int) int {
	m := a
	if b > m {
		m = b
	}
	if c > m {
		m = c
	}
	return m
}

// QuotaDecision is the result of a non-starvation headroom check.
type QuotaDecision struct {
	Allowed    bool
	DeferUntil time.Time
	Reason     string
}

// ProfileLookupCounter returns the rolling 24h Threads profile_lookup count for accountID.
type ProfileLookupCounter func(ctx context.Context, accountID string, since time.Time) (int, error)

// QuotaGuardConfig tunes the non-starvation headroom thresholds.
type QuotaGuardConfig struct {
	IGThresholdPct            int
	IGDeferDelay              time.Duration
	ThreadsProfileLookupLimit int
	ThreadsDeferPct           int
	ThreadsDeferDelay         time.Duration
}

// QuotaGuard enforces non-starvation headroom rules for background intel polling:
//   - Instagram: defer +15m when BUC/App-Usage >= 60% or quota.Breaker is open.
//   - Threads: defer +1h when rolling 24h profile_lookup >= 70% (>= 700/1000).
type QuotaGuard struct {
	db                   *store.DB
	breaker              *quota.Breaker
	usage                *UsageTracker
	clk                  clock.Clock
	cfg                  QuotaGuardConfig
	profileLookupCounter ProfileLookupCounter
}

// NewQuotaGuard constructs a QuotaGuard with safe defaults.
func NewQuotaGuard(
	db *store.DB,
	breaker *quota.Breaker,
	usage *UsageTracker,
	clk clock.Clock,
	cfg QuotaGuardConfig,
) *QuotaGuard {
	if clk == nil {
		clk = clock.Real{}
	}
	if cfg.IGThresholdPct <= 0 {
		cfg.IGThresholdPct = IGUsageDeferThresholdPct
	}
	if cfg.IGDeferDelay <= 0 {
		cfg.IGDeferDelay = IGUsageDeferDelay
	}
	if cfg.ThreadsProfileLookupLimit <= 0 {
		cfg.ThreadsProfileLookupLimit = DefaultThreadsProfileLookupLimit
	}
	if cfg.ThreadsDeferPct <= 0 {
		cfg.ThreadsDeferPct = ThreadsProfileLookupDeferPct
	}
	if cfg.ThreadsDeferDelay <= 0 {
		cfg.ThreadsDeferDelay = ThreadsProfileLookupDeferDelay
	}
	return &QuotaGuard{
		db:      db,
		breaker: breaker,
		usage:   usage,
		clk:     clk,
		cfg:     cfg,
	}
}

// WithProfileLookupCounter overrides how rolling 24h profile_lookup counts are read (useful in tests).
func (g *QuotaGuard) WithProfileLookupCounter(fn ProfileLookupCounter) *QuotaGuard {
	g.profileLookupCounter = fn
	return g
}

// CheckIG verifies whether Instagram Business Discovery polling has sufficient headroom.
func (g *QuotaGuard) CheckIG(ctx context.Context, accountID string) (QuotaDecision, error) {
	if g == nil {
		return QuotaDecision{Allowed: true}, nil
	}
	now := g.clk.Now().UTC()

	if g.usage != nil {
		if pct := g.usage.MaxPct(accountID, now); pct >= g.cfg.IGThresholdPct {
			return QuotaDecision{
				Allowed:    false,
				DeferUntil: now.Add(g.cfg.IGDeferDelay),
				Reason:     fmt.Sprintf("ig_usage_headroom:%d%%>=%d%%", pct, g.cfg.IGThresholdPct),
			}, nil
		}
	}

	if g.breaker != nil {
		st, err := g.breaker.Status(ctx, accountID, domain.BucketPosts)
		if err != nil {
			return QuotaDecision{}, err
		}
		if st.Open {
			return QuotaDecision{
				Allowed:    false,
				DeferUntil: now.Add(g.cfg.IGDeferDelay),
				Reason:     "ig_breaker_open:" + st.Reason,
			}, nil
		}
	}

	return QuotaDecision{Allowed: true}, nil
}

// CheckThreadsProfileLookup verifies whether Threads profile_lookup polling has >= 30% headroom.
func (g *QuotaGuard) CheckThreadsProfileLookup(ctx context.Context, accountID string) (QuotaDecision, error) {
	if g == nil {
		return QuotaDecision{Allowed: true}, nil
	}
	now := g.clk.Now().UTC()
	since := now.Add(-24 * time.Hour)

	var (
		count int
		err   error
	)
	switch {
	case g.profileLookupCounter != nil:
		count, err = g.profileLookupCounter(ctx, accountID, since)
	case g.db != nil && g.db.SQL() != nil:
		err = g.db.SQL().QueryRowContext(ctx, `
SELECT COUNT(*)
FROM quota_ledger
WHERE account_id = ?
  AND bucket = ?
  AND state IN ('reserved', 'committed')
  AND at > ?`,
			accountID, string(BucketProfileLookup), formatTime(since),
		).Scan(&count)
	default:
		return QuotaDecision{Allowed: true}, nil
	}
	if err != nil {
		return QuotaDecision{}, fmt.Errorf("intel: count threads profile_lookup usage: %w", err)
	}

	threshold := (g.cfg.ThreadsProfileLookupLimit * g.cfg.ThreadsDeferPct) / 100
	if threshold <= 0 {
		threshold = 1
	}
	if count >= threshold {
		return QuotaDecision{
			Allowed:    false,
			DeferUntil: now.Add(g.cfg.ThreadsDeferDelay),
			Reason:     fmt.Sprintf("threads_profile_lookup_headroom:%d/%d", count, g.cfg.ThreadsProfileLookupLimit),
		}, nil
	}
	return QuotaDecision{Allowed: true}, nil
}
