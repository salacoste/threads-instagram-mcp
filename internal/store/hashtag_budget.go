package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

const (
	// IGHashtagBudgetLimit is Meta's maximum unique hashtag searches per Instagram account
	// within a rolling 7-day window (STORY-22-02 / FR-207).
	IGHashtagBudgetLimit = 30

	// IGHashtagBudgetWindow is the rolling 7-day window for Instagram hashtag search budget.
	IGHashtagBudgetWindow = 7 * 24 * time.Hour
)

// HashtagBudgetStatus describes the rolling 7-day Instagram hashtag search budget for an account.
type HashtagBudgetStatus struct {
	Used      int       `json:"used"`
	Limit     int       `json:"limit"`
	Remaining int       `json:"remaining"`
	ResetsAt  time.Time `json:"resets_at,omitempty"`
}

// HashtagBudgetResult is returned by HashtagBudgetStore.LookupOrReserve.
type HashtagBudgetResult struct {
	HashtagID string
	Cached    bool
	Status    HashtagBudgetStatus
}

// HashtagBudgetStore persists and enforces Instagram's 30 unique hashtags per rolling 7-day
// window budget across SQLite WAL and PostgreSQL 17 (STORY-22-02 / FR-207).
type HashtagBudgetStore struct {
	db *DB
}

// NewHashtagBudgetStore constructs a HashtagBudgetStore backed by db.
func NewHashtagBudgetStore(db *DB) *HashtagBudgetStore {
	return &HashtagBudgetStore{db: db}
}

// BudgetStatus returns the current rolling 7-day hashtag budget status for (principalID, accountID)
// at now, excluding entries with first_seen_at <= now - 7*24h.
func (s *HashtagBudgetStore) BudgetStatus(
	ctx context.Context,
	principalID, accountID string,
	now time.Time,
) (HashtagBudgetStatus, error) {
	if s == nil || s.db == nil || s.db.sqlDB == nil {
		return HashtagBudgetStatus{}, errs.New(errs.CodeInternal, "hashtag budget store is not initialized")
	}
	if strings.TrimSpace(principalID) == "" {
		return HashtagBudgetStatus{}, errs.InvalidArgument("principal_id", "principal_id is required")
	}
	if strings.TrimSpace(accountID) == "" {
		return HashtagBudgetStatus{}, errs.InvalidArgument("account_id", "account_id is required")
	}
	if now.IsZero() {
		now = s.db.now()
	}
	cutoffStr := formatTime(now.UTC().Add(-IGHashtagBudgetWindow))

	var (
		used      int
		oldestStr string
	)
	err := s.db.sqlDB.QueryRowContext(ctx, `
SELECT COUNT(*), COALESCE(MIN(first_seen_at), '')
FROM ig_hashtag_budget
WHERE principal_id = ? AND account_id = ? AND first_seen_at > ?`,
		principalID, accountID, cutoffStr,
	).Scan(&used, &oldestStr)
	if err != nil {
		return HashtagBudgetStatus{}, fmt.Errorf("store: query hashtag budget status: %w", err)
	}
	return buildHashtagBudgetStatus(used, oldestStr)
}

// LookupOrReserve enforces the rolling 30/7d Instagram hashtag budget for (principalID, accountID):
//   - Prunes rows with first_seen_at <= now - 7*24h.
//   - If normalizedTag is already cached within the window, returns the cached hashtag_id at 0 budget cost
//     without invoking fetchIDFn.
//   - If 30 distinct hashtags are already active in the window, fails fast with errs.CodeQuotaExceeded
//     (including details.resets_at = oldest_first_seen_at + 7*24h) without invoking fetchIDFn.
//   - Otherwise invokes fetchIDFn outside the DB lock and persists the new (normalizedTag, hashtag_id)
//     in a serialized transaction (using DB.SerializeWrite on Postgres).
func (s *HashtagBudgetStore) LookupOrReserve(
	ctx context.Context,
	principalID, accountID, normalizedTag string,
	now time.Time,
	fetchIDFn func(ctx context.Context) (string, error),
) (HashtagBudgetResult, error) {
	if s == nil || s.db == nil || s.db.sqlDB == nil {
		return HashtagBudgetResult{}, errs.New(errs.CodeInternal, "hashtag budget store is not initialized")
	}
	if strings.TrimSpace(principalID) == "" {
		return HashtagBudgetResult{}, errs.InvalidArgument("principal_id", "principal_id is required")
	}
	if strings.TrimSpace(accountID) == "" {
		return HashtagBudgetResult{}, errs.InvalidArgument("account_id", "account_id is required")
	}
	if strings.TrimSpace(normalizedTag) == "" {
		return HashtagBudgetResult{}, errs.InvalidArgument("hashtag", "normalized hashtag is required")
	}
	if fetchIDFn == nil {
		return HashtagBudgetResult{}, errs.New(errs.CodeInternal, "hashtag fetch function is nil")
	}
	if now.IsZero() {
		now = s.db.now()
	}
	now = now.UTC()
	cutoffStr := formatTime(now.Add(-IGHashtagBudgetWindow))
	lockKey := "ig_hashtag_budget:" + principalID + ":" + accountID

	// Phase 1: prune expired entries, return cached ID if present, or reject if full.
	var (
		cachedRes HashtagBudgetResult
		hitCache  bool
		quotaErr  error
	)
	err := retryBudgetBusy(ctx, func() error {
		hitCache = false
		quotaErr = nil
		return s.withSerializedTx(ctx, lockKey, func(tx *sql.Tx) error {
			if err := pruneExpiredHashtags(ctx, tx, principalID, accountID, cutoffStr); err != nil {
				return err
			}
			if id, ok, err := lookupCachedHashtag(ctx, tx, principalID, accountID, normalizedTag); err != nil {
				return err
			} else if ok {
				st, err := queryBudgetStatusTx(ctx, tx, principalID, accountID)
				if err != nil {
					return err
				}
				cachedRes = HashtagBudgetResult{HashtagID: id, Cached: true, Status: st}
				hitCache = true
				return nil
			}
			st, err := queryBudgetStatusTx(ctx, tx, principalID, accountID)
			if err != nil {
				return err
			}
			if st.Used >= IGHashtagBudgetLimit {
				quotaErr = hashtagQuotaExceededError(st)
				return nil
			}
			return nil
		})
	})
	if err != nil {
		return HashtagBudgetResult{}, err
	}
	if hitCache {
		return cachedRes, nil
	}
	if quotaErr != nil {
		return HashtagBudgetResult{}, quotaErr
	}

	// Fetch outside any DB lock so Meta HTTP latency never blocks SQLite/Postgres writers.
	fetchedID, err := fetchIDFn(ctx)
	if err != nil {
		return HashtagBudgetResult{}, err
	}
	fetchedID = strings.TrimSpace(fetchedID)
	if fetchedID == "" {
		return HashtagBudgetResult{}, errs.New(errs.CodeInternal, "hashtag lookup returned empty hashtag_id")
	}

	// Phase 2: re-acquire serialized write lock, re-check cache & cap, and persist.
	var finalRes HashtagBudgetResult
	err = retryBudgetBusy(ctx, func() error {
		quotaErr = nil
		return s.withSerializedTx(ctx, lockKey, func(tx *sql.Tx) error {
			if err := pruneExpiredHashtags(ctx, tx, principalID, accountID, cutoffStr); err != nil {
				return err
			}
			if id, ok, err := lookupCachedHashtag(ctx, tx, principalID, accountID, normalizedTag); err != nil {
				return err
			} else if ok {
				st, err := queryBudgetStatusTx(ctx, tx, principalID, accountID)
				if err != nil {
					return err
				}
				finalRes = HashtagBudgetResult{HashtagID: id, Cached: true, Status: st}
				return nil
			}
			st, err := queryBudgetStatusTx(ctx, tx, principalID, accountID)
			if err != nil {
				return err
			}
			if st.Used >= IGHashtagBudgetLimit {
				quotaErr = hashtagQuotaExceededError(st)
				return nil
			}
			_, err = tx.ExecContext(ctx, `
INSERT INTO ig_hashtag_budget (principal_id, account_id, normalized_hashtag, hashtag_id, first_seen_at)
VALUES (?, ?, ?, ?, ?)`,
				principalID, accountID, normalizedTag, fetchedID, formatTime(now),
			)
			if err != nil {
				return fmt.Errorf("store: insert ig_hashtag_budget: %w", err)
			}
			updated, err := queryBudgetStatusTx(ctx, tx, principalID, accountID)
			if err != nil {
				return err
			}
			finalRes = HashtagBudgetResult{HashtagID: fetchedID, Cached: false, Status: updated}
			return nil
		})
	})
	if err != nil {
		return HashtagBudgetResult{}, err
	}
	if quotaErr != nil {
		return HashtagBudgetResult{}, quotaErr
	}
	return finalRes, nil
}

func (s *HashtagBudgetStore) withSerializedTx(ctx context.Context, lockKey string, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin hashtag budget tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if err := s.db.SerializeWrite(ctx, tx, lockKey); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit hashtag budget tx: %w", err)
	}
	committed = true
	return nil
}

func pruneExpiredHashtags(ctx context.Context, tx *sql.Tx, principalID, accountID, cutoffStr string) error {
	if _, err := tx.ExecContext(ctx, `
DELETE FROM ig_hashtag_budget
WHERE principal_id = ? AND account_id = ? AND first_seen_at <= ?`,
		principalID, accountID, cutoffStr,
	); err != nil {
		return fmt.Errorf("store: prune expired hashtags: %w", err)
	}
	return nil
}

func lookupCachedHashtag(ctx context.Context, tx *sql.Tx, principalID, accountID, normalizedTag string) (string, bool, error) {
	var id string
	err := tx.QueryRowContext(ctx, `
SELECT hashtag_id
FROM ig_hashtag_budget
WHERE principal_id = ? AND account_id = ? AND normalized_hashtag = ?`,
		principalID, accountID, normalizedTag,
	).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("store: lookup cached hashtag: %w", err)
	}
	return id, true, nil
}

func queryBudgetStatusTx(ctx context.Context, tx *sql.Tx, principalID, accountID string) (HashtagBudgetStatus, error) {
	var (
		used      int
		oldestStr string
	)
	if err := tx.QueryRowContext(ctx, `
SELECT COUNT(*), COALESCE(MIN(first_seen_at), '')
FROM ig_hashtag_budget
WHERE principal_id = ? AND account_id = ?`,
		principalID, accountID,
	).Scan(&used, &oldestStr); err != nil {
		return HashtagBudgetStatus{}, fmt.Errorf("store: query hashtag budget status tx: %w", err)
	}
	return buildHashtagBudgetStatus(used, oldestStr)
}

func buildHashtagBudgetStatus(used int, oldestStr string) (HashtagBudgetStatus, error) {
	remaining := IGHashtagBudgetLimit - used
	if remaining < 0 {
		remaining = 0
	}
	st := HashtagBudgetStatus{
		Used:      used,
		Limit:     IGHashtagBudgetLimit,
		Remaining: remaining,
	}
	if used > 0 && oldestStr != "" {
		oldest, err := parseTime(oldestStr)
		if err != nil {
			return HashtagBudgetStatus{}, fmt.Errorf("store: parse hashtag first_seen_at %q: %w", oldestStr, err)
		}
		st.ResetsAt = oldest.Add(IGHashtagBudgetWindow).UTC()
	}
	return st, nil
}

func hashtagQuotaExceededError(st HashtagBudgetStatus) *errs.Error {
	details := errs.WithDetails{
		"used":      st.Used,
		"limit":     st.Limit,
		"remaining": 0,
	}
	hint := "Instagram limits each account to 30 unique hashtag searches per rolling 7 days."
	if !st.ResetsAt.IsZero() {
		resetsAt := st.ResetsAt.UTC().Format(time.RFC3339)
		details["resets_at"] = resetsAt
		hint = fmt.Sprintf("Instagram limits each account to 30 unique hashtag searches per rolling 7 days. Next slot resets at %s.", resetsAt)
	}
	return errs.New(
		errs.CodeQuotaExceeded,
		fmt.Sprintf("instagram hashtag search quota exceeded (%d/%d unique hashtags in rolling 7-day window)", st.Used, st.Limit),
		details,
		errs.WithHint(hint),
	)
}

func retryBudgetBusy(ctx context.Context, fn func() error) error {
	const maxAttempts = 32
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		err := fn()
		if err == nil || !IsRetryable(err) {
			return err
		}
		lastErr = err
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if attempt < 4 {
			runtime.Gosched()
			continue
		}
		timer := time.NewTimer(time.Duration(attempt-2) * 2 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return lastErr
}
