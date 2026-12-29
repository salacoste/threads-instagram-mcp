package quota

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	// DefaultStaleAfter is the default snapshot age after which Guard refreshes from Meta (FR-061 AC1).
	DefaultStaleAfter = 15 * time.Minute
	// DefaultThresholdPct is the default remaining-quota fraction that triggers a live refresh (10%).
	DefaultThresholdPct = 0.10
	// DefaultIGStaleAfter is the snapshot age after which Guard refreshes IG limits before Reserve (STORY-16-05).
	DefaultIGStaleAfter = 5 * time.Minute
	// DefaultIGMaxFallbackAge is the maximum age of an IG snapshot eligible for 5xx/timeout fallback (STORY-16-05).
	DefaultIGMaxFallbackAge = 1 * time.Hour
)

// LimitSource is the narrow port for fetching live publishing quota counters from Meta.
// internal/quota must not import internal/meta/*; internal/app wires Meta's client here.
type LimitSource interface {
	PublishingLimit(ctx context.Context, accountID string) (domain.LimitSnapshot, error)
}

// GuardConfig configures Guard refresh behavior (STORY-08-02).
type GuardConfig struct {
	// StaleAfter is the maximum snapshot age before a live refresh is requested.
	// Strict comparison: now.Sub(snap.At) > StaleAfter triggers a refresh. Default: 15m.
	StaleAfter time.Duration
	// ThresholdPct is the fraction of the bucket's limit at or below which a live refresh is requested.
	// Remaining <= ceil(Limit * ThresholdPct) triggers a refresh. Default: 0.10.
	ThresholdPct float64
}

// GuardOption configures optional dependencies on Guard.
type GuardOption func(*Guard)

// WithBreaker attaches a per-account write breaker checked before quota reservation.
func WithBreaker(b *Breaker) GuardOption {
	return func(g *Guard) {
		g.breaker = b
	}
}

// WithLogger sets the structured logger used for snapshot fallback warnings.
func WithLogger(l *slog.Logger) GuardOption {
	return func(g *Guard) {
		g.logger = l
	}
}

// WithIGLimitSource attaches a dedicated LimitSource for Instagram (BucketIGPosts).
// When unset, Guard uses the primary LimitSource passed to NewGuard.
func WithIGLimitSource(src LimitSource) GuardOption {
	return func(g *Guard) {
		g.igSrc = src
	}
}

// StoredSnapshot represents one persisted quota_snapshots row for an account and bucket.
type StoredSnapshot struct {
	AccountID      string
	Bucket         domain.Bucket
	At             time.Time
	QuotaUsage     int
	QuotaTotal     int
	Window         time.Duration
	ConfigJSON     string
	ExhaustedUntil time.Time
}

// IGQuotaStatus summarizes live or fallback Instagram publishing quota for an account (STORY-16-05).
type IGQuotaStatus struct {
	Bucket        domain.Bucket
	Limit         int
	WindowSeconds int
	Used          int
	Reserved      int
	Remaining     int
	ResetsAt      time.Time
	Source        string
	FetchedAt     time.Time
}

// BucketStatus summarizes local usage, Meta snapshot state, and effective remaining quota for one bucket.
type BucketStatus struct {
	Bucket         domain.Bucket
	LocalUsed      int
	Limit          int
	EffectiveRem   int
	ResetsAt       time.Time
	Snapshot       *StoredSnapshot
	ExhaustedUntil time.Time
}

// AccountQuotaStatus summarizes quota and breaker state for an account across all buckets.
type AccountQuotaStatus struct {
	AccountID string
	Buckets   map[domain.Bucket]BucketStatus
	Breaker   *BreakerStatus
}

// Guard enforces per-account quotas and write breakers before reserving from the local Ledger (STORY-08-02).
type Guard struct {
	db      *store.DB
	ledger  *Ledger
	src     LimitSource
	igSrc   LimitSource
	clk     clock.Clock
	cfg     GuardConfig
	breaker *Breaker
	logger  *slog.Logger
}

// NewGuard constructs a Guard with optional breaker and logger hooks.
func NewGuard(db *store.DB, ledger *Ledger, src LimitSource, clk clock.Clock, cfg GuardConfig, opts ...GuardOption) *Guard {
	if clk == nil {
		clk = clock.Real{}
	}
	if cfg.StaleAfter <= 0 {
		cfg.StaleAfter = DefaultStaleAfter
	}
	if cfg.ThresholdPct <= 0 {
		cfg.ThresholdPct = DefaultThresholdPct
	}
	g := &Guard{
		db:     db,
		ledger: ledger,
		src:    src,
		clk:    clk,
		cfg:    cfg,
		logger: slog.Default(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(g)
		}
	}
	if g.logger == nil {
		g.logger = slog.Default()
	}
	return g
}

// Reserve checks the optional write breaker, refreshes Meta's publishing limit when the local
// remaining quota is at or below the threshold or the latest snapshot is missing/stale,
// enforces exhaustion marks and effective remaining quota, and reserves one unit in the Ledger.
func (g *Guard) Reserve(ctx context.Context, accountID string, bucket domain.Bucket, opID string) (ReservationID, error) {
	if err := validateBucket(bucket); err != nil {
		return "", err
	}
	if bucket == domain.BucketIGPosts {
		return g.reserveIG(ctx, accountID, opID)
	}

	if g.breaker != nil {
		if err := g.breaker.Check(ctx, accountID, bucket); err != nil {
			return "", err
		}
	}

	usage, err := g.ledger.Usage(ctx, accountID, bucket)
	if err != nil {
		return "", err
	}

	now := g.clk.Now().UTC()
	snap, hasSnap, err := g.Snapshot(ctx, accountID, bucket)
	if err != nil {
		return "", err
	}

	// If the bucket is currently marked exhausted from an upstream limit error and the
	// snapshot is still fresh, refuse immediately without calling Meta (AC7).
	if hasSnap && !snap.ExhaustedUntil.IsZero() && now.Before(snap.ExhaustedUntil) && now.Sub(snap.At) <= g.cfg.StaleAfter {
		return "", quotaExceededError(bucket, laterTime(usage.ResetsAt, snap.ExhaustedUntil))
	}

	threshold := int(math.Ceil(float64(usage.Limit) * g.cfg.ThresholdPct))
	lowLocal := usage.Remaining <= threshold
	stale := !hasSnap || now.Sub(snap.At) > g.cfg.StaleAfter

	if (lowLocal || stale) && g.src != nil {
		live, fetchErr := g.src.PublishingLimit(ctx, accountID)
		if fetchErr != nil {
			// AC9: fall back to local count, log a warning, do not block writes if local > 0.
			g.logger.WarnContext(ctx, "quota snapshot refresh failed; falling back to local ledger",
				"account_id", accountID,
				"bucket", string(bucket),
				"error", fetchErr,
			)
		} else {
			newSnap := buildStoredSnapshot(accountID, bucket, now, live, usage.Limit, snap)
			if persistErr := g.persistSnapshot(ctx, newSnap); persistErr != nil {
				return "", persistErr
			}
			snap = newSnap
			hasSnap = true
		}
	}

	if hasSnap && !snap.ExhaustedUntil.IsZero() && now.Before(snap.ExhaustedUntil) {
		return "", quotaExceededError(bucket, laterTime(usage.ResetsAt, snap.ExhaustedUntil))
	}

	effectiveRem := usage.Remaining
	if hasSnap {
		metaRem := snapshotRemaining(snap, usage.Limit)
		if metaRem < effectiveRem {
			effectiveRem = metaRem
		}
	}

	if effectiveRem <= 0 {
		resetsAt := usage.ResetsAt
		if resetsAt.IsZero() {
			resetsAt = now.Add(Window)
		}
		return "", quotaExceededError(bucket, resetsAt)
	}

	resID, err := g.ledger.Reserve(ctx, accountID, bucket, opID)
	if err != nil {
		var bf *BucketFull
		if errors.As(err, &bf) {
			resetsAt := bf.ResetsAt
			if resetsAt.IsZero() {
				resetsAt = now.Add(Window)
			}
			return "", quotaExceededError(bucket, resetsAt)
		}
		return "", err
	}
	return resID, nil
}

// ObserveUpstream inspects an upstream write error and, when IsLimitError(err) is true,
// marks (accountID, bucket) exhausted in quota_snapshots until now + 24h.
func (g *Guard) ObserveUpstream(ctx context.Context, accountID string, bucket domain.Bucket, upstreamErr error) error {
	if !IsLimitError(upstreamErr) {
		return nil
	}
	if err := validateBucket(bucket); err != nil {
		return err
	}

	now := g.clk.Now().UTC()
	exhaustedUntil := now.Add(Window)

	limit := DefaultLimits[bucket]
	if bucket == domain.BucketIGPosts {
		if existing, ok, err := g.Snapshot(ctx, accountID, bucket); err == nil && ok && existing.QuotaTotal > 0 {
			limit = existing.QuotaTotal
		}
	} else if g.ledger != nil {
		if l, ok := g.ledger.limits[bucket]; ok && l > 0 {
			limit = l
		}
	}

	snap := StoredSnapshot{
		AccountID:      accountID,
		Bucket:         bucket,
		At:             now,
		QuotaUsage:     limit,
		QuotaTotal:     limit,
		ExhaustedUntil: exhaustedUntil,
	}
	return g.persistSnapshot(ctx, snap)
}

// Snapshot returns the latest persisted snapshot for (accountID, bucket), if any.
func (g *Guard) Snapshot(ctx context.Context, accountID string, bucket domain.Bucket) (StoredSnapshot, bool, error) {
	if err := validateBucket(bucket); err != nil {
		return StoredSnapshot{}, false, err
	}

	var (
		atStr          string
		quotaUsage     int
		configJSON     string
		exhaustedUntil string
	)
	err := g.db.SQL().QueryRowContext(ctx, `
		SELECT at, quota_usage, config_json, exhausted_until
		FROM quota_snapshots
		WHERE account_id = ? AND bucket = ?
		ORDER BY at DESC
		LIMIT 1
	`, accountID, string(bucket)).Scan(&atStr, &quotaUsage, &configJSON, &exhaustedUntil)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return StoredSnapshot{}, false, nil
		}
		return StoredSnapshot{}, false, fmt.Errorf("quota: query snapshot (%s, %s): %w", accountID, bucket, err)
	}

	at, err := parseTime(atStr)
	if err != nil {
		return StoredSnapshot{}, false, fmt.Errorf("quota: parse snapshot at: %w", err)
	}
	exh, err := parseTime(exhaustedUntil)
	if err != nil {
		return StoredSnapshot{}, false, fmt.Errorf("quota: parse snapshot exhausted_until: %w", err)
	}

	quotaTotal, window := extractBucketConfigFromJSON(bucket, configJSON)
	return StoredSnapshot{
		AccountID:      accountID,
		Bucket:         bucket,
		At:             at.UTC(),
		QuotaUsage:     quotaUsage,
		QuotaTotal:     quotaTotal,
		Window:         window,
		ConfigJSON:     configJSON,
		ExhaustedUntil: exh.UTC(),
	}, true, nil
}

// Status returns a combined view of local usage, latest snapshots, and optional breaker status
// for accountID across all buckets (used by threads_get_quota and quota resources).
func (g *Guard) Status(ctx context.Context, accountID string) (AccountQuotaStatus, error) {
	buckets := []domain.Bucket{
		domain.BucketPosts,
		domain.BucketReplies,
		domain.BucketDeletes,
		domain.BucketLocationSearch,
		domain.BucketKeywordSearch,
	}

	now := g.clk.Now().UTC()
	out := AccountQuotaStatus{
		AccountID: accountID,
		Buckets:   make(map[domain.Bucket]BucketStatus, len(buckets)),
	}

	for _, b := range buckets {
		usage, err := g.ledger.Usage(ctx, accountID, b)
		if err != nil {
			return AccountQuotaStatus{}, err
		}
		snap, hasSnap, err := g.Snapshot(ctx, accountID, b)
		if err != nil {
			return AccountQuotaStatus{}, err
		}

		bs := BucketStatus{
			Bucket:       b,
			LocalUsed:    usage.Used,
			Limit:        usage.Limit,
			EffectiveRem: usage.Remaining,
			ResetsAt:     usage.ResetsAt,
		}
		if hasSnap {
			snapCopy := snap
			bs.Snapshot = &snapCopy
			metaRem := snapshotRemaining(snap, usage.Limit)
			if metaRem < bs.EffectiveRem {
				bs.EffectiveRem = metaRem
			}
			if !snap.ExhaustedUntil.IsZero() && now.Before(snap.ExhaustedUntil) {
				bs.ExhaustedUntil = snap.ExhaustedUntil
				bs.EffectiveRem = 0
				bs.ResetsAt = laterTime(bs.ResetsAt, snap.ExhaustedUntil)
			}
		}
		out.Buckets[b] = bs
	}

	if g.breaker != nil {
		st, err := g.breaker.Status(ctx, accountID, domain.BucketPosts)
		if err != nil {
			return AccountQuotaStatus{}, err
		}
		out.Breaker = &st
	}

	return out, nil
}

func (g *Guard) persistSnapshot(ctx context.Context, s StoredSnapshot) error {
	at := s.At.UTC()
	exhStr := ""
	if !s.ExhaustedUntil.IsZero() {
		exhStr = formatTime(s.ExhaustedUntil)
	}

	// quota_snapshots has PRIMARY KEY (account_id, at). If a different bucket already occupies
	// the exact nanosecond timestamp (e.g. under a fixed test clock), advance by 1ns to avoid
	// overwriting the other bucket's row.
	for attempt := 0; attempt < 16; attempt++ {
		atStr := formatTime(at)
		var existingBucket string
		err := g.db.SQL().QueryRowContext(ctx,
			`SELECT bucket FROM quota_snapshots WHERE account_id = ? AND at = ?`,
			s.AccountID, atStr,
		).Scan(&existingBucket)
		if err == nil && existingBucket != string(s.Bucket) {
			at = at.Add(time.Nanosecond)
			continue
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("quota: check snapshot slot (%s, %s): %w", s.AccountID, s.Bucket, err)
		}

		_, err = g.db.SQL().ExecContext(ctx, `
			INSERT INTO quota_snapshots (account_id, at, quota_usage, config_json, bucket, exhausted_until)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(account_id, at) DO UPDATE SET
				quota_usage = excluded.quota_usage,
				config_json = excluded.config_json,
				bucket = excluded.bucket,
				exhausted_until = excluded.exhausted_until
		`, s.AccountID, atStr, s.QuotaUsage, s.ConfigJSON, string(s.Bucket), exhStr)
		if err != nil {
			return fmt.Errorf("quota: persist snapshot (%s, %s): %w", s.AccountID, s.Bucket, err)
		}
		return nil
	}
	return fmt.Errorf("quota: persist snapshot (%s, %s): could not allocate timestamp slot", s.AccountID, s.Bucket)
}

func buildStoredSnapshot(accountID string, bucket domain.Bucket, now time.Time, live domain.LimitSnapshot, fallbackLimit int, prev StoredSnapshot) StoredSnapshot {
	usage, total := extractBucketUsageAndTotal(bucket, live)
	if total <= 0 && bucket != domain.BucketIGPosts {
		total = fallbackLimit
	}
	window := time.Duration(live.QuotaDuration) * time.Second
	configJSON := live.ConfigJSON
	if configJSON == "" {
		if bucket == domain.BucketIGPosts {
			if raw, err := json.Marshal(struct {
				Config struct {
					QuotaTotal    int `json:"quota_total"`
					QuotaDuration int `json:"quota_duration"`
				} `json:"config"`
				QuotaUsage int `json:"quota_usage"`
			}{
				Config: struct {
					QuotaTotal    int `json:"quota_total"`
					QuotaDuration int `json:"quota_duration"`
				}{
					QuotaTotal:    total,
					QuotaDuration: live.QuotaDuration,
				},
				QuotaUsage: usage,
			}); err == nil {
				configJSON = string(raw)
			}
		} else if raw, err := json.Marshal(live); err == nil {
			configJSON = string(raw)
		}
	}
	if window <= 0 {
		_, parsedWin := extractBucketConfigFromJSON(bucket, configJSON)
		window = parsedWin
	}
	if window <= 0 && bucket != domain.BucketIGPosts {
		window = Window
	}

	rem := total - usage
	if rem < 0 {
		rem = 0
	}

	// A snapshot showing remaining > 0 clears any prior exhaustion mark (STORY-08-02).
	var exhaustedUntil time.Time
	if rem == 0 && !prev.ExhaustedUntil.IsZero() && now.Before(prev.ExhaustedUntil) {
		exhaustedUntil = prev.ExhaustedUntil
	}

	return StoredSnapshot{
		AccountID:      accountID,
		Bucket:         bucket,
		At:             now,
		QuotaUsage:     usage,
		QuotaTotal:     total,
		Window:         window,
		ConfigJSON:     configJSON,
		ExhaustedUntil: exhaustedUntil,
	}
}

func extractBucketUsageAndTotal(bucket domain.Bucket, live domain.LimitSnapshot) (usage, total int) {
	switch bucket {
	case domain.BucketPosts, domain.BucketIGPosts:
		return live.QuotaUsage, live.QuotaTotal
	case domain.BucketReplies:
		return live.ReplyQuotaUsage, live.ReplyQuotaTotal
	case domain.BucketDeletes:
		return live.DeleteQuotaUsage, live.DeleteQuotaTotal
	case domain.BucketLocationSearch, domain.BucketKeywordSearch, domain.BucketProfileLookup:
		return 0, 0
	default:
		return 0, 0
	}
}

func extractBucketConfigFromJSON(bucket domain.Bucket, configJSON string) (int, time.Duration) {
	if configJSON == "" {
		return 0, 0
	}
	if bucket == domain.BucketIGPosts {
		return parseIGConfigJSON(configJSON)
	}
	var live domain.LimitSnapshot
	if err := json.Unmarshal([]byte(configJSON), &live); err != nil {
		return 0, 0
	}
	_, total := extractBucketUsageAndTotal(bucket, live)
	return total, Window
}

func parseIGConfigJSON(configJSON string) (int, time.Duration) {
	if configJSON == "" {
		return 0, 0
	}
	var raw struct {
		QuotaTotal    int `json:"quota_total"`
		QuotaDuration int `json:"quota_duration"`
		Config        *struct {
			QuotaTotal    int `json:"quota_total"`
			QuotaDuration int `json:"quota_duration"`
		} `json:"config,omitempty"`
	}
	if err := json.Unmarshal([]byte(configJSON), &raw); err != nil {
		return 0, 0
	}
	total := raw.QuotaTotal
	durSec := raw.QuotaDuration
	if raw.Config != nil {
		if raw.Config.QuotaTotal > 0 {
			total = raw.Config.QuotaTotal
		}
		if raw.Config.QuotaDuration > 0 {
			durSec = raw.Config.QuotaDuration
		}
	}
	var win time.Duration
	if durSec > 0 {
		win = time.Duration(durSec) * time.Second
	}
	return total, win
}

func snapshotRemaining(snap StoredSnapshot, fallbackLimit int) int {
	total := snap.QuotaTotal
	if total <= 0 {
		total = fallbackLimit
	}
	rem := total - snap.QuotaUsage
	if rem < 0 {
		return 0
	}
	return rem
}

func laterTime(a, b time.Time) time.Time {
	if a.IsZero() {
		return b
	}
	if b.IsZero() {
		return a
	}
	if b.After(a) {
		return b
	}
	return a
}

func quotaExceededError(bucket domain.Bucket, resetsAt time.Time) *errs.Error {
	return errs.New(
		errs.CodeQuotaExceeded,
		fmt.Sprintf("quota exceeded for bucket %s", bucket),
		errs.WithDetails{
			"bucket":    string(bucket),
			"resets_at": resetsAt.UTC().Format(time.RFC3339),
		},
	)
}

func (g *Guard) limitSourceFor(bucket domain.Bucket) LimitSource {
	if bucket == domain.BucketIGPosts && g.igSrc != nil {
		return g.igSrc
	}
	return g.src
}

// IGQuota fetches the latest Instagram publishing limit from Meta (always refreshing on read)
// and falls back to the last persisted snapshot if it is younger than 1 hour.
func (g *Guard) IGQuota(ctx context.Context, accountID string) (IGQuotaStatus, error) {
	now := g.clk.Now().UTC()
	prevSnap, hasPrev, err := g.Snapshot(ctx, accountID, domain.BucketIGPosts)
	if err != nil {
		return IGQuotaStatus{}, err
	}

	var (
		snap   StoredSnapshot
		source string
	)
	src := g.limitSourceFor(domain.BucketIGPosts)
	if src != nil {
		live, fetchErr := src.PublishingLimit(ctx, accountID)
		if fetchErr != nil {
			if !isTransientLimitFetchError(fetchErr) {
				return IGQuotaStatus{}, fetchErr
			}
			if !hasPrev || prevSnap.QuotaTotal <= 0 || now.Sub(prevSnap.At) >= DefaultIGMaxFallbackAge {
				return IGQuotaStatus{}, errs.New(
					errs.CodeUnavailable,
					fmt.Sprintf("instagram publishing limit unavailable for %s: %v", accountID, fetchErr),
				)
			}
			g.logger.WarnContext(ctx, "instagram quota snapshot refresh failed; falling back to cached snapshot",
				"account_id", accountID,
				"snapshot_age", now.Sub(prevSnap.At).String(),
				"error", fetchErr,
			)
			snap = prevSnap
			source = "snapshot"
		} else {
			newSnap := buildStoredSnapshot(accountID, domain.BucketIGPosts, now, live, 0, prevSnap)
			if newSnap.QuotaTotal <= 0 {
				return IGQuotaStatus{}, errs.New(errs.CodeUnavailable, "instagram publishing limit missing quota_total")
			}
			if persistErr := g.persistSnapshot(ctx, newSnap); persistErr != nil {
				return IGQuotaStatus{}, persistErr
			}
			snap = newSnap
			source = "api"
		}
	} else {
		if !hasPrev || prevSnap.QuotaTotal <= 0 || now.Sub(prevSnap.At) >= DefaultIGMaxFallbackAge {
			return IGQuotaStatus{}, errs.New(
				errs.CodeUnavailable,
				fmt.Sprintf("instagram publishing limit unavailable for %s", accountID),
			)
		}
		snap = prevSnap
		source = "snapshot"
	}

	window := snap.Window
	if window <= 0 {
		window = Window
	}
	reserved, commitsAfterSnap, oldestCommit, err := g.igLedgerStats(ctx, accountID, now.Add(-window), snap.At)
	if err != nil {
		return IGQuotaStatus{}, err
	}
	if source == "api" {
		commitsAfterSnap = 0
	}

	used := snap.QuotaUsage + commitsAfterSnap
	remaining := snap.QuotaTotal - used - reserved
	if remaining < 0 {
		remaining = 0
	}
	var resetsAt time.Time
	if !oldestCommit.IsZero() {
		resetsAt = oldestCommit.Add(window)
	}

	return IGQuotaStatus{
		Bucket:        domain.BucketIGPosts,
		Limit:         snap.QuotaTotal,
		WindowSeconds: int(window.Seconds()),
		Used:          used,
		Reserved:      reserved,
		Remaining:     remaining,
		ResetsAt:      resetsAt,
		Source:        source,
		FetchedAt:     snap.At.UTC(),
	}, nil
}

func (g *Guard) reserveIG(ctx context.Context, accountID, opID string) (ReservationID, error) {
	// Preserve Reserve idempotency even if the bucket has since filled.
	if opID != "" {
		var existingID string
		err := g.db.SQL().QueryRowContext(ctx,
			`SELECT id FROM quota_ledger WHERE op_id = ? AND bucket = ? LIMIT 1`,
			opID, string(domain.BucketIGPosts),
		).Scan(&existingID)
		if err == nil {
			return ReservationID(existingID), nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", fmt.Errorf("quota: reserve ig lookup existing (%s): %w", opID, err)
		}
	}

	now := g.clk.Now().UTC()
	snap, hasSnap, err := g.Snapshot(ctx, accountID, domain.BucketIGPosts)
	if err != nil {
		return "", err
	}

	stale := !hasSnap || snap.QuotaTotal <= 0 || now.Sub(snap.At) > DefaultIGStaleAfter
	if stale {
		src := g.limitSourceFor(domain.BucketIGPosts)
		if src != nil {
			live, fetchErr := src.PublishingLimit(ctx, accountID)
			if fetchErr != nil {
				if !isTransientLimitFetchError(fetchErr) {
					return "", fetchErr
				}
				if !hasSnap || snap.QuotaTotal <= 0 || now.Sub(snap.At) >= DefaultIGMaxFallbackAge {
					return "", errs.New(
						errs.CodeUnavailable,
						fmt.Sprintf("instagram publishing limit unavailable for %s: %v", accountID, fetchErr),
					)
				}
				g.logger.WarnContext(ctx, "instagram quota snapshot refresh failed; using cached snapshot",
					"account_id", accountID,
					"snapshot_age", now.Sub(snap.At).String(),
					"error", fetchErr,
				)
			} else {
				newSnap := buildStoredSnapshot(accountID, domain.BucketIGPosts, now, live, 0, snap)
				if newSnap.QuotaTotal <= 0 {
					return "", errs.New(errs.CodeUnavailable, "instagram publishing limit missing quota_total")
				}
				if persistErr := g.persistSnapshot(ctx, newSnap); persistErr != nil {
					return "", persistErr
				}
				snap = newSnap
				hasSnap = true
			}
		} else if !hasSnap || snap.QuotaTotal <= 0 || now.Sub(snap.At) >= DefaultIGMaxFallbackAge {
			return "", errs.New(
				errs.CodeUnavailable,
				fmt.Sprintf("instagram publishing limit unavailable for %s", accountID),
			)
		}
	}

	window := snap.Window
	if window <= 0 {
		window = Window
	}
	reserved, commitsAfterSnap, oldestCommit, err := g.igLedgerStats(ctx, accountID, now.Add(-window), snap.At)
	if err != nil {
		return "", err
	}
	used := snap.QuotaUsage + commitsAfterSnap
	var resetsAt time.Time
	if !oldestCommit.IsZero() {
		resetsAt = oldestCommit.Add(window)
	}

	if hasSnap && !snap.ExhaustedUntil.IsZero() && now.Before(snap.ExhaustedUntil) {
		return "", igQuotaExceededError(snap.QuotaTotal, used, reserved, laterTime(resetsAt, snap.ExhaustedUntil))
	}

	if used+reserved >= snap.QuotaTotal {
		return "", igQuotaExceededError(snap.QuotaTotal, used, reserved, resetsAt)
	}

	resID, err := g.ledger.Reserve(ctx, accountID, domain.BucketIGPosts, opID)
	if err != nil {
		var bf *BucketFull
		if errors.As(err, &bf) {
			return "", igQuotaExceededError(snap.QuotaTotal, used, reserved, laterTime(resetsAt, bf.ResetsAt))
		}
		return "", err
	}
	return resID, nil
}

func (g *Guard) igLedgerStats(ctx context.Context, accountID string, cutoff, snapAt time.Time) (reserved, commitsAfterSnap int, oldestCommit time.Time, err error) {
	snapAtStr := ""
	if !snapAt.IsZero() {
		snapAtStr = formatTime(snapAt)
	}
	var oldestStr string
	err = g.db.SQL().QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN state = ? THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN state = ? AND ? != '' AND at > ? THEN 1 ELSE 0 END), 0),
			COALESCE(MIN(CASE WHEN state = ? THEN at ELSE NULL END), '')
		FROM quota_ledger
		WHERE account_id = ? AND bucket = ? AND state IN (?, ?) AND at > ?
	`,
		stateReserved,
		stateCommitted, snapAtStr, snapAtStr,
		stateCommitted,
		accountID, string(domain.BucketIGPosts), stateReserved, stateCommitted, formatTime(cutoff),
	).Scan(&reserved, &commitsAfterSnap, &oldestStr)
	if err != nil {
		return 0, 0, time.Time{}, fmt.Errorf("quota: ig ledger stats (%s): %w", accountID, err)
	}
	if oldestStr != "" {
		oldestCommit, err = parseTime(oldestStr)
		if err != nil {
			return 0, 0, time.Time{}, fmt.Errorf("quota: parse oldest ig commit: %w", err)
		}
	}
	return reserved, commitsAfterSnap, oldestCommit, nil
}

func igQuotaExceededError(limit, used, reserved int, resetsAt time.Time) *errs.Error {
	details := errs.WithDetails{
		"bucket":   string(domain.BucketIGPosts),
		"limit":    limit,
		"used":     used,
		"reserved": reserved,
	}
	if resetsAt.IsZero() {
		details["resets_at"] = nil
	} else {
		details["resets_at"] = resetsAt.UTC().Format(time.RFC3339)
	}
	return errs.New(
		errs.CodeQuotaExceeded,
		fmt.Sprintf("quota exceeded for bucket %s (%d+%d >= %d)", domain.BucketIGPosts, used, reserved, limit),
		details,
	)
}

func isTransientLimitFetchError(err error) bool {
	if err == nil {
		return false
	}
	e, ok := errs.As(err)
	if !ok {
		return true
	}
	return e.Code == errs.CodeUnavailable ||
		e.Code == errs.CodeRateLimited ||
		e.Code == errs.CodeUpstreamError ||
		e.Code == errs.CodeInternal
}
