package quota

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	// DefaultMaxWritesPerHour is the default hourly per-account write breaker cap (STORY-08-03, OQ-11).
	DefaultMaxWritesPerHour = 30
	// DefaultDaySoftFraction is the default per-bucket 24h soft breaker fraction (80% of Meta quota).
	DefaultDaySoftFraction = 0.80

	// ActBreakerTripped is the audit action recorded the first time a breaker trips in a window.
	ActBreakerTripped = "quota.breaker_tripped"

	breakerReasonHourly    = "max_writes_per_hour"
	breakerReasonDailySoft = "daily_soft"
	breakerHourWindow      = time.Hour
)

// AuditAppender is the narrow port satisfied by *audit.Log.
type AuditAppender interface {
	Append(ctx context.Context, e audit.Entry) (int64, error)
}

// BreakerConfig configures per-account write breakers (STORY-08-03).
type BreakerConfig struct {
	// MaxWritesPerHour is the maximum writes across posts, replies, and deletes in 1 hour.
	// Values <= 0 default to DefaultMaxWritesPerHour (30).
	MaxWritesPerHour int
	// MaxWritesPerDaySoft optionally sets an explicit per-bucket 24h soft cap.
	// When 0, DaySoftFraction of the bucket's 24h limit is used unless DisableDaySoft is true.
	MaxWritesPerDaySoft int
	// DaySoftFraction is the fraction of each bucket's 24h limit that trips the daily soft breaker.
	// Values <= 0 default to DefaultDaySoftFraction (0.80) unless DisableDaySoft is true.
	DaySoftFraction float64
	// DisableDaySoft disables the daily soft breaker check when true.
	DisableDaySoft bool
}

// BreakerStatus summarizes the current derived breaker state for an account and bucket.
type BreakerStatus struct {
	Open             bool
	Reason           string
	HourlyCount      int
	HourlyLimit      int
	DailyCount       int
	DailySoftLimit   int
	DailySoftWarning bool
	ResetsAt         time.Time
	LastResetAt      time.Time
}

// Breaker derives per-account write circuit-breaker state from quota_ledger and breaker_resets.
// No in-memory trip state is kept so breaker state survives restarts (STORY-08-03).
type Breaker struct {
	db       *store.DB
	ledger   *Ledger
	clk      clock.Clock
	auditLog AuditAppender
	cfg      BreakerConfig
}

// NewBreaker constructs a Breaker backed by db and ledger.
func NewBreaker(db *store.DB, ledger *Ledger, clk clock.Clock, auditLog AuditAppender, cfg BreakerConfig) *Breaker {
	if clk == nil {
		clk = clock.Real{}
	}
	if cfg.MaxWritesPerHour <= 0 {
		cfg.MaxWritesPerHour = DefaultMaxWritesPerHour
	}
	if !cfg.DisableDaySoft && cfg.DaySoftFraction <= 0 {
		cfg.DaySoftFraction = DefaultDaySoftFraction
	}
	return &Breaker{
		db:       db,
		ledger:   ledger,
		clk:      clk,
		auditLog: auditLog,
		cfg:      cfg,
	}
}

func isWriteBucket(bucket domain.Bucket) bool {
	switch bucket {
	case domain.BucketPosts, domain.BucketReplies, domain.BucketDeletes:
		return true
	case domain.BucketLocationSearch, domain.BucketKeywordSearch, domain.BucketIGPosts, domain.BucketProfileLookup:
		return false
	default:
		return false
	}
}

// Check verifies whether a write in bucket is permitted for accountID.
// Non-write buckets (location_search, keyword_search) are always permitted.
// Returns *errs.Error with CodeCircuitOpen when the hourly or daily-soft breaker is open.
func (b *Breaker) Check(ctx context.Context, accountID string, bucket domain.Bucket) error {
	if err := validateBucket(bucket); err != nil {
		return err
	}
	if !isWriteBucket(bucket) {
		return nil
	}

	st, windowStart, err := b.evaluate(ctx, accountID, bucket)
	if err != nil {
		return err
	}
	if !st.Open {
		return nil
	}

	limit := st.HourlyLimit
	count := st.HourlyCount
	if st.Reason == breakerReasonDailySoft {
		limit = st.DailySoftLimit
		count = st.DailyCount
	}

	b.recordTripAudit(ctx, accountID, st.Reason, count, limit, windowStart)

	details := errs.WithDetails{
		"reason":    st.Reason,
		"bucket":    string(bucket),
		"count":     count,
		"limit":     limit,
		"resets_at": st.ResetsAt.UTC().Format(time.RFC3339),
	}
	return errs.New(
		errs.CodeCircuitOpen,
		fmt.Sprintf("write breaker open for %s (%s: %d/%d)", accountID, st.Reason, count, limit),
		details,
	)
}

// Allow is an alias for Check matching the STORY-08-03 specification.
func (b *Breaker) Allow(ctx context.Context, accountID string, bucket domain.Bucket) error {
	return b.Check(ctx, accountID, bucket)
}

// Status returns the current derived breaker status for (accountID, bucket).
func (b *Breaker) Status(ctx context.Context, accountID string, bucket domain.Bucket) (BreakerStatus, error) {
	if err := validateBucket(bucket); err != nil {
		return BreakerStatus{}, err
	}
	st, _, err := b.evaluate(ctx, accountID, bucket)
	return st, err
}

// Reset records a human breaker reset in breaker_resets at clk.Now() and appends
// an audit.ActBreakerReset entry when an audit log is attached.
func (b *Breaker) Reset(ctx context.Context, accountID, actor, reason string) error {
	if accountID == "" {
		return errs.InvalidArgument("account", "account_id is required")
	}
	if actor == "" {
		actor = "human"
	}
	now := b.clk.Now().UTC()

	_, err := b.db.SQL().ExecContext(ctx, `
		INSERT INTO breaker_resets (account_id, at, actor, reason)
		VALUES (?, ?, ?, ?)
	`, accountID, formatTime(now), actor, reason)
	if err != nil {
		return fmt.Errorf("quota: breaker reset insert (%s): %w", accountID, err)
	}

	if b.auditLog != nil {
		detail := map[string]any{
			"account_id": accountID,
			"via":        "cli",
		}
		if reason != "" {
			detail["reason"] = reason
		}
		_, err = b.auditLog.Append(ctx, audit.Entry{
			At:     now,
			Actor:  actor,
			Action: audit.ActBreakerReset,
			Target: accountID,
			Detail: detail,
		})
		if err != nil {
			return fmt.Errorf("quota: breaker reset audit (%s): %w", accountID, err)
		}
	}
	return nil
}

func (b *Breaker) evaluate(ctx context.Context, accountID string, bucket domain.Bucket) (BreakerStatus, time.Time, error) {
	now := b.clk.Now().UTC()

	lastResetAt, err := b.latestResetAt(ctx, accountID)
	if err != nil {
		return BreakerStatus{}, time.Time{}, err
	}

	hourCutoff := now.Add(-breakerHourWindow)
	if !lastResetAt.IsZero() && lastResetAt.After(hourCutoff) {
		hourCutoff = lastResetAt
	}

	var (
		hourlyCount int
		hourlyMinAt string
	)
	err = b.db.SQL().QueryRowContext(ctx, `
		SELECT COUNT(*), COALESCE(MIN(at), '')
		FROM quota_ledger
		WHERE account_id = ?
		  AND bucket IN (?, ?, ?)
		  AND state IN (?, ?)
		  AND at > ?
	`,
		accountID,
		string(domain.BucketPosts), string(domain.BucketReplies), string(domain.BucketDeletes),
		stateReserved, stateCommitted,
		formatTime(hourCutoff),
	).Scan(&hourlyCount, &hourlyMinAt)
	if err != nil {
		return BreakerStatus{}, time.Time{}, fmt.Errorf("quota: breaker hourly count (%s): %w", accountID, err)
	}

	st := BreakerStatus{
		HourlyCount: hourlyCount,
		HourlyLimit: b.cfg.MaxWritesPerHour,
		LastResetAt: lastResetAt,
	}

	// Daily soft computation for write buckets.
	dayCutoff := now.Add(-Window)
	if !lastResetAt.IsZero() && lastResetAt.After(dayCutoff) {
		dayCutoff = lastResetAt
	}

	var (
		dailyCount int
		dailyMinAt string
	)
	if isWriteBucket(bucket) {
		err = b.db.SQL().QueryRowContext(ctx, `
			SELECT COUNT(*), COALESCE(MIN(at), '')
			FROM quota_ledger
			WHERE account_id = ?
			  AND bucket = ?
			  AND state IN (?, ?)
			  AND at > ?
		`, accountID, string(bucket), stateReserved, stateCommitted, formatTime(dayCutoff)).Scan(&dailyCount, &dailyMinAt)
		if err != nil {
			return BreakerStatus{}, time.Time{}, fmt.Errorf("quota: breaker daily count (%s, %s): %w", accountID, bucket, err)
		}
		st.DailyCount = dailyCount
		st.DailySoftLimit = b.dailySoftLimit(bucket)
		if st.DailySoftLimit > 0 && dailyCount >= st.DailySoftLimit {
			st.DailySoftWarning = true
		}
	}

	if hourlyCount >= b.cfg.MaxWritesPerHour {
		st.Open = true
		st.Reason = breakerReasonHourly
		resetsAt := now.Add(breakerHourWindow)
		if hourlyMinAt != "" {
			if oldest, parseErr := parseTime(hourlyMinAt); parseErr == nil {
				resetsAt = oldest.Add(breakerHourWindow)
			}
		}
		st.ResetsAt = resetsAt
		return st, hourCutoff, nil
	}

	if isWriteBucket(bucket) && st.DailySoftLimit > 0 && dailyCount >= st.DailySoftLimit {
		st.Open = true
		st.Reason = breakerReasonDailySoft
		resetsAt := now.Add(Window)
		if dailyMinAt != "" {
			if oldest, parseErr := parseTime(dailyMinAt); parseErr == nil {
				resetsAt = oldest.Add(Window)
			}
		}
		st.ResetsAt = resetsAt
		return st, dayCutoff, nil
	}

	return st, hourCutoff, nil
}

func (b *Breaker) dailySoftLimit(bucket domain.Bucket) int {
	if b.cfg.MaxWritesPerDaySoft > 0 {
		return b.cfg.MaxWritesPerDaySoft
	}
	if b.cfg.DisableDaySoft || b.cfg.DaySoftFraction <= 0 {
		return 0
	}
	limit := DefaultLimits[bucket]
	if b.ledger != nil {
		if l, ok := b.ledger.limits[bucket]; ok && l > 0 {
			limit = l
		}
	}
	return int(math.Floor(float64(limit) * b.cfg.DaySoftFraction))
}

func (b *Breaker) latestResetAt(ctx context.Context, accountID string) (time.Time, error) {
	var maxAt string
	err := b.db.SQL().QueryRowContext(ctx, `
		SELECT COALESCE(MAX(at), '')
		FROM breaker_resets
		WHERE account_id = ?
	`, accountID).Scan(&maxAt)
	if err != nil {
		return time.Time{}, fmt.Errorf("quota: breaker latest reset (%s): %w", accountID, err)
	}
	if maxAt == "" {
		return time.Time{}, nil
	}
	t, err := parseTime(maxAt)
	if err != nil {
		return time.Time{}, fmt.Errorf("quota: breaker parse reset timestamp: %w", err)
	}
	return t.UTC(), nil
}

func (b *Breaker) recordTripAudit(ctx context.Context, accountID, reason string, count, limit int, windowStart time.Time) {
	if b.auditLog == nil {
		return
	}
	var existing int
	err := b.db.SQL().QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM audit_log
		WHERE target = ? AND action = ? AND at > ?
	`, accountID, ActBreakerTripped, formatTime(windowStart)).Scan(&existing)
	if err != nil || existing > 0 {
		return
	}
	_, _ = b.auditLog.Append(ctx, audit.Entry{
		At:     b.clk.Now().UTC(),
		Actor:  "system",
		Action: ActBreakerTripped,
		Target: accountID,
		Detail: map[string]any{
			"account_id": accountID,
			"reason":     reason,
			"count":      count,
			"limit":      limit,
		},
	})
}
