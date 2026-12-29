package quota

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// sortableTimeLayout is fixed-width UTC RFC3339 with nanosecond precision so SQLite
// string comparisons (<, >, MIN) match chronological order to the nanosecond.
const sortableTimeLayout = "2006-01-02T15:04:05.000000000Z"

const (
	stateReserved  = "reserved"
	stateCommitted = "committed"
	stateReleased  = "released"
)

// ErrCounterOnlyBucket is returned by Reserve when called on a counter-only bucket (keyword_search).
var ErrCounterOnlyBucket = errors.New("quota: bucket is counter-only and does not accept reservations")

// ErrNotCounterBucket is returned by Record when called on a bucket that requires reservations.
var ErrNotCounterBucket = errors.New("quota: bucket does not support counter-only Record")

// ReservationID identifies a single row in quota_ledger.
type ReservationID string

// BucketFull is returned by Reserve when the account has reached the rolling 24h limit for Bucket.
type BucketFull struct {
	Bucket   domain.Bucket
	Limit    int
	ResetsAt time.Time
}

// Error implements the error interface.
func (e *BucketFull) Error() string {
	if e == nil {
		return "quota: bucket full"
	}
	return fmt.Sprintf("quota: bucket %s full (limit %d, resets at %s)", e.Bucket, e.Limit, e.ResetsAt.UTC().Format(time.RFC3339Nano))
}

// Usage describes an account's current rolling 24-hour usage for a bucket.
type Usage struct {
	Used      int
	Limit     int
	Remaining int
	ResetsAt  time.Time
}

// Ledger tracks per-account rolling 24-hour Meta quota usage in SQLite.
type Ledger struct {
	db     *store.DB
	clk    clock.Clock
	ids    idgen.IDGen
	limits Limits
}

// NewLedger constructs a Ledger backed by db using clk, ids, and limits.
// If limits is nil, DefaultLimits is used.
func NewLedger(db *store.DB, clk clock.Clock, ids idgen.IDGen, limits Limits) *Ledger {
	if clk == nil {
		clk = clock.Real{}
	}
	if ids == nil {
		ids = idgen.NewULID(clk, rand.Reader)
	}
	return &Ledger{
		db:     db,
		clk:    clk,
		ids:    ids,
		limits: cloneLimits(limits),
	}
}

func formatTime(t time.Time) string {
	return t.UTC().Format(sortableTimeLayout)
}

func parseTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339Nano, s)
}

func validateBucket(bucket domain.Bucket) error {
	switch bucket {
	case domain.BucketPosts,
		domain.BucketReplies,
		domain.BucketDeletes,
		domain.BucketLocationSearch,
		domain.BucketKeywordSearch,
		domain.BucketIGPosts,
		domain.BucketProfileLookup:
		return nil
	default:
		return fmt.Errorf("quota: unknown bucket %q", bucket)
	}
}

type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (l *Ledger) resolveBucketPolicy(ctx context.Context, q rowQuerier, accountID string, bucket domain.Bucket) (int, time.Duration, error) {
	if bucket != domain.BucketIGPosts {
		return l.limits[bucket], Window, nil
	}
	var configJSON string
	err := q.QueryRowContext(ctx, `
		SELECT config_json
		FROM quota_snapshots
		WHERE account_id = ? AND bucket = ?
		ORDER BY at DESC
		LIMIT 1
	`, accountID, string(bucket)).Scan(&configJSON)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if custom, ok := l.limits[bucket]; ok && custom > 0 {
				return custom, Window, nil
			}
			return 0, 0, errs.New(errs.CodeUnavailable, fmt.Sprintf("instagram publishing limit snapshot unavailable for account %s", accountID))
		}
		return 0, 0, fmt.Errorf("quota: lookup snapshot policy (%s, %s): %w", accountID, bucket, err)
	}
	total, win := parseIGConfigJSON(configJSON)
	if total <= 0 {
		if custom, ok := l.limits[bucket]; ok && custom > 0 {
			total = custom
		} else {
			return 0, 0, errs.New(errs.CodeUnavailable, fmt.Sprintf("instagram publishing limit snapshot missing quota_total for account %s", accountID))
		}
	}
	if win <= 0 {
		win = Window
	}
	return total, win, nil
}

// Reserve atomically reserves one unit of quota for (accountID, bucket, opID) in a single
// SQLite immediate transaction. Calling Reserve again for the same (opID, bucket) returns the
// existing ReservationID without inserting a duplicate row.
func (l *Ledger) Reserve(ctx context.Context, accountID string, bucket domain.Bucket, opID string) (ReservationID, error) {
	if err := validateBucket(bucket); err != nil {
		return "", err
	}
	if bucket == domain.BucketKeywordSearch {
		return "", ErrCounterOnlyBucket
	}

	// Run store.DB.InTx so commit hooks (such as testkit.DB.FailNextCommit) are honoured
	// before the reservation is persisted.
	if err := l.db.InTx(ctx, func(store.Repos) error { return nil }); err != nil {
		return "", fmt.Errorf("quota: reserve pre-commit hook: %w", err)
	}

	tx, err := l.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("quota: reserve begin tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if err := l.db.SerializeWrite(ctx, tx, "quota_ledger:"+accountID+":"+string(bucket)); err != nil {
		return "", fmt.Errorf("quota: reserve serialize write (%s, %s): %w", accountID, bucket, err)
	}

	// Idempotent check for the same (opID, bucket).
	if opID != "" {
		var existingID string
		err := tx.QueryRowContext(ctx,
			`SELECT id FROM quota_ledger WHERE op_id = ? AND bucket = ? LIMIT 1`,
			opID, string(bucket),
		).Scan(&existingID)
		if err == nil {
			if err := tx.Commit(); err != nil {
				return "", fmt.Errorf("quota: reserve idempotent commit: %w", err)
			}
			committed = true
			return ReservationID(existingID), nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", fmt.Errorf("quota: reserve lookup existing (%s, %s): %w", opID, bucket, err)
		}
	}

	limit, window, err := l.resolveBucketPolicy(ctx, tx, accountID, bucket)
	if err != nil {
		return "", err
	}

	now := l.clk.Now().UTC()
	cutoff := formatTime(now.Add(-window))

	var (
		used  int
		minAt string
	)
	err = tx.QueryRowContext(ctx, `
		SELECT COUNT(*), COALESCE(MIN(at), '')
		FROM quota_ledger
		WHERE account_id = ? AND bucket = ? AND state IN (?, ?) AND at > ?
	`, accountID, string(bucket), stateReserved, stateCommitted, cutoff).Scan(&used, &minAt)
	if err != nil {
		return "", fmt.Errorf("quota: reserve count (%s, %s): %w", accountID, bucket, err)
	}

	if used >= limit {
		var resetsAt time.Time
		if minAt != "" {
			oldest, parseErr := parseTime(minAt)
			if parseErr != nil {
				return "", fmt.Errorf("quota: reserve parse oldest timestamp: %w", parseErr)
			}
			resetsAt = oldest.Add(window)
		}
		return "", &BucketFull{
			Bucket:   bucket,
			Limit:    limit,
			ResetsAt: resetsAt,
		}
	}

	resID := l.ids.New("qres")
	_, err = tx.ExecContext(ctx, `
		INSERT INTO quota_ledger (id, account_id, bucket, at, op_id, state)
		VALUES (?, ?, ?, ?, ?, ?)
	`, resID, accountID, string(bucket), formatTime(now), opID, stateReserved)
	if err != nil {
		return "", fmt.Errorf("quota: reserve insert (%s, %s): %w", accountID, bucket, err)
	}

	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("quota: reserve commit: %w", err)
	}
	committed = true
	return ReservationID(resID), nil
}

// Commit transitions a reservation from reserved to committed.
// Committing an already committed entry is a no-op; committing a released entry returns store.ErrConflict.
func (l *Ledger) Commit(ctx context.Context, id ReservationID) error {
	return l.transitionState(ctx, id, stateCommitted, stateReleased)
}

// Release transitions a reservation from reserved to released.
// Releasing an already released entry is a no-op; releasing a committed entry returns store.ErrConflict.
func (l *Ledger) Release(ctx context.Context, id ReservationID) error {
	return l.transitionState(ctx, id, stateReleased, stateCommitted)
}

func (l *Ledger) transitionState(ctx context.Context, id ReservationID, target, conflict string) error {
	tx, err := l.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("quota: %s begin tx: %w", target, err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	var cur string
	err = tx.QueryRowContext(ctx, `SELECT state FROM quota_ledger WHERE id = ?`, string(id)).Scan(&cur)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return store.ErrNotFound
		}
		return fmt.Errorf("quota: select reservation %s: %w", id, err)
	}

	switch cur {
	case target:
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("quota: %s noop commit: %w", target, err)
		}
		committed = true
		return nil
	case conflict:
		return store.ErrConflict
	case stateReserved:
		_, err = tx.ExecContext(ctx,
			`UPDATE quota_ledger SET state = ? WHERE id = ? AND state = ?`,
			target, string(id), stateReserved,
		)
		if err != nil {
			return fmt.Errorf("quota: update reservation %s to %s: %w", id, target, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("quota: %s commit: %w", target, err)
		}
		committed = true
		return nil
	default:
		return fmt.Errorf("quota: unexpected reservation state %q for %s", cur, id)
	}
}

// Usage returns the rolling window usage summary for (accountID, bucket) at the clock's current time.
func (l *Ledger) Usage(ctx context.Context, accountID string, bucket domain.Bucket) (Usage, error) {
	if err := validateBucket(bucket); err != nil {
		return Usage{}, err
	}

	limit, window, err := l.resolveBucketPolicy(ctx, l.db.SQL(), accountID, bucket)
	if err != nil {
		return Usage{}, err
	}

	now := l.clk.Now().UTC()
	cutoff := formatTime(now.Add(-window))

	var (
		used  int
		minAt string
	)
	err = l.db.SQL().QueryRowContext(ctx, `
		SELECT COUNT(*), COALESCE(MIN(at), '')
		FROM quota_ledger
		WHERE account_id = ? AND bucket = ? AND state IN (?, ?) AND at > ?
	`, accountID, string(bucket), stateReserved, stateCommitted, cutoff).Scan(&used, &minAt)
	if err != nil {
		return Usage{}, fmt.Errorf("quota: usage (%s, %s): %w", accountID, bucket, err)
	}

	remaining := limit - used
	if remaining < 0 {
		remaining = 0
	}

	var resetsAt time.Time
	if used > 0 && minAt != "" {
		oldest, err := parseTime(minAt)
		if err != nil {
			return Usage{}, fmt.Errorf("quota: usage parse oldest timestamp: %w", err)
		}
		resetsAt = oldest.Add(window)
	}

	return Usage{
		Used:      used,
		Limit:     limit,
		Remaining: remaining,
		ResetsAt:  resetsAt,
	}, nil
}

// Record inserts a committed counter-only entry with an empty op_id at the clock's current time.
// Allowed for keyword_search and location_search; returns ErrNotCounterBucket for other buckets.
func (l *Ledger) Record(ctx context.Context, accountID string, bucket domain.Bucket) error {
	switch bucket {
	case domain.BucketKeywordSearch, domain.BucketLocationSearch, domain.BucketProfileLookup:
		// allowed counter-only / search buckets
	case domain.BucketPosts, domain.BucketReplies, domain.BucketDeletes, domain.BucketIGPosts:
		return ErrNotCounterBucket
	default:
		return fmt.Errorf("quota: unknown bucket %q", bucket)
	}

	id := l.ids.New("qrec")
	now := l.clk.Now().UTC()
	_, err := l.db.SQL().ExecContext(ctx, `
		INSERT INTO quota_ledger (id, account_id, bucket, at, op_id, state)
		VALUES (?, ?, ?, ?, '', ?)
	`, id, accountID, string(bucket), formatTime(now), stateCommitted)
	if err != nil {
		return fmt.Errorf("quota: record (%s, %s): %w", accountID, bucket, err)
	}
	return nil
}

// Count returns the number of reserved or committed entries for (accountID, bucket)
// in the half-open rolling window (now-window, now].
func (l *Ledger) Count(ctx context.Context, accountID string, bucket domain.Bucket, now time.Time) (int, error) {
	if err := validateBucket(bucket); err != nil {
		return 0, err
	}

	window := Window
	if bucket == domain.BucketIGPosts {
		if _, w, err := l.resolveBucketPolicy(ctx, l.db.SQL(), accountID, bucket); err == nil && w > 0 {
			window = w
		}
	}

	cutoff := formatTime(now.UTC().Add(-window))
	var count int
	err := l.db.SQL().QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM quota_ledger
		WHERE account_id = ? AND bucket = ? AND state IN (?, ?) AND at > ?
	`, accountID, string(bucket), stateReserved, stateCommitted, cutoff).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("quota: count (%s, %s): %w", accountID, bucket, err)
	}
	return count, nil
}

// ApplyPhase updates all reserved ledger entries belonging to opID according to phase:
// PUBLISHED commits them; FAILED, CANCELLED and EXPIRED release them; all other phases are no-ops.
func (l *Ledger) ApplyPhase(ctx context.Context, opID string, phase domain.Phase) error {
	var target string
	switch phase {
	case domain.PUBLISHED:
		target = stateCommitted
	case domain.FAILED, domain.CANCELLED, domain.EXPIRED, domain.MISSED:
		target = stateReleased
	case domain.PREPARED,
		domain.APPROVED,
		domain.SCHEDULED,
		domain.CONTAINER_CREATED,
		domain.CONTAINER_READY,
		domain.PUBLISHING,
		domain.OUTCOME_UNKNOWN:
		return nil
	default:
		return fmt.Errorf("quota: unknown phase %q", phase)
	}

	if opID == "" {
		return nil
	}

	_, err := l.db.SQL().ExecContext(ctx,
		`UPDATE quota_ledger SET state = ? WHERE op_id = ? AND state = ?`,
		target, opID, stateReserved,
	)
	if err != nil {
		return fmt.Errorf("quota: apply phase %s for op %s: %w", phase, opID, err)
	}
	return nil
}
