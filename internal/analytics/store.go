package analytics

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// Fixed-width UTC RFC3339Nano format guarantees strict lexicographical ordering in both
// SQLite TEXT and PostgreSQL TEXT columns.
const snapshotTimeLayout = "2006-01-02T15:04:05.000000000Z"

// Store persists longitudinal analytics snapshots in SQLite WAL or PostgreSQL 17
// with strict principal_id isolation on every query.
type Store struct {
	db  *store.DB
	clk clock.Clock
	idg idgen.IDGen
}

// NewStore constructs a Store backed by db.
func NewStore(db *store.DB, clk clock.Clock, idg idgen.IDGen) *Store {
	if clk == nil {
		clk = clock.Real{}
	}
	if idg == nil {
		idg = idgen.NewULID(clk, nil)
	}
	return &Store{
		db:  db,
		clk: clk,
		idg: idg,
	}
}

// Insert persists a single analytics snapshot row.
func (s *Store) Insert(ctx context.Context, snap Snapshot) error {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return errs.New(errs.CodeInternal, "analytics store is not initialized")
	}
	principalID := strings.TrimSpace(snap.PrincipalID)
	if principalID == "" {
		return errs.InvalidArgument("principal_id", "principal_id is required")
	}
	accountID := strings.TrimSpace(snap.AccountID)
	if accountID == "" {
		return errs.InvalidArgument("account_id", "account_id is required")
	}
	platform := strings.ToLower(strings.TrimSpace(snap.Platform))
	if !isValidPlatform(platform) {
		return errs.InvalidArgument("platform", fmt.Sprintf("unsupported platform %q; allowed: threads, instagram", snap.Platform))
	}

	id := strings.TrimSpace(snap.ID)
	if id == "" {
		id = s.idg.New("snap")
	}
	capturedAt := snap.CapturedAt
	if capturedAt.IsZero() {
		capturedAt = s.clk.Now()
	}
	capturedAtStr := formatSnapshotTime(capturedAt)

	periodMap := snap.PeriodMetrics
	if periodMap == nil {
		periodMap = map[string]int{}
	}
	periodJSON, err := json.Marshal(periodMap)
	if err != nil {
		return fmt.Errorf("analytics: marshal period_metrics: %w", err)
	}

	mediaSlice := snap.MediaMetrics
	if mediaSlice == nil {
		mediaSlice = []MediaMetric{}
	}
	mediaJSON, err := json.Marshal(mediaSlice)
	if err != nil {
		return fmt.Errorf("analytics: marshal media_metrics: %w", err)
	}

	_, err = s.db.SQL().ExecContext(ctx, `
INSERT INTO analytics_snapshots (
    id, principal_id, account_id, platform, captured_at,
    followers_count, media_count, period_metrics_json, media_metrics_json
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, principalID, accountID, platform, capturedAtStr,
		snap.FollowersCount, snap.MediaCount, string(periodJSON), string(mediaJSON),
	)
	if err != nil {
		return fmt.Errorf("analytics: insert snapshot: %w", err)
	}
	return nil
}

// ListRange returns all snapshots for (principalID, accountID, platform) with
// since <= captured_at <= until (zero bounds are unconstrained), ordered oldest first.
func (s *Store) ListRange(
	ctx context.Context,
	principalID, accountID, platform string,
	since, until time.Time,
) ([]Snapshot, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return nil, errs.New(errs.CodeInternal, "analytics store is not initialized")
	}
	if err := validateScope(principalID, accountID, platform); err != nil {
		return nil, err
	}

	var (
		clauses = []string{"principal_id = ?", "account_id = ?", "platform = ?"}
		args    = []any{strings.TrimSpace(principalID), strings.TrimSpace(accountID), strings.ToLower(strings.TrimSpace(platform))}
	)
	if !since.IsZero() {
		clauses = append(clauses, "captured_at >= ?")
		args = append(args, formatSnapshotTime(since))
	}
	if !until.IsZero() {
		clauses = append(clauses, "captured_at <= ?")
		args = append(args, formatSnapshotTime(until))
	}

	query := `
SELECT id, principal_id, account_id, platform, captured_at,
       followers_count, media_count, period_metrics_json, media_metrics_json
FROM analytics_snapshots
WHERE ` + strings.Join(clauses, " AND ") + `
ORDER BY captured_at ASC, id ASC`

	rows, err := s.db.SQL().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("analytics: list range: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]Snapshot, 0)
	for rows.Next() {
		snap, err := scanSnapshot(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, snap)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("analytics: list range rows: %w", err)
	}
	return out, nil
}

// LatestBefore returns the most recent snapshot for (principalID, accountID, platform)
// captured at or before before. Returns (nil, nil) when no matching snapshot exists.
func (s *Store) LatestBefore(
	ctx context.Context,
	principalID, accountID, platform string,
	before time.Time,
) (*Snapshot, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return nil, errs.New(errs.CodeInternal, "analytics store is not initialized")
	}
	if err := validateScope(principalID, accountID, platform); err != nil {
		return nil, err
	}
	if before.IsZero() {
		return s.Latest(ctx, principalID, accountID, platform)
	}

	row := s.db.SQL().QueryRowContext(ctx, `
SELECT id, principal_id, account_id, platform, captured_at,
       followers_count, media_count, period_metrics_json, media_metrics_json
FROM analytics_snapshots
WHERE principal_id = ? AND account_id = ? AND platform = ? AND captured_at <= ?
ORDER BY captured_at DESC, id DESC
LIMIT 1`,
		strings.TrimSpace(principalID),
		strings.TrimSpace(accountID),
		strings.ToLower(strings.TrimSpace(platform)),
		formatSnapshotTime(before),
	)
	snap, err := scanSnapshot(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("analytics: latest before: %w", err)
	}
	return &snap, nil
}

// Latest returns the most recent snapshot for (principalID, accountID, platform).
// Returns (nil, nil) when no matching snapshot exists.
func (s *Store) Latest(
	ctx context.Context,
	principalID, accountID, platform string,
) (*Snapshot, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return nil, errs.New(errs.CodeInternal, "analytics store is not initialized")
	}
	if err := validateScope(principalID, accountID, platform); err != nil {
		return nil, err
	}

	row := s.db.SQL().QueryRowContext(ctx, `
SELECT id, principal_id, account_id, platform, captured_at,
       followers_count, media_count, period_metrics_json, media_metrics_json
FROM analytics_snapshots
WHERE principal_id = ? AND account_id = ? AND platform = ?
ORDER BY captured_at DESC, id DESC
LIMIT 1`,
		strings.TrimSpace(principalID),
		strings.TrimSpace(accountID),
		strings.ToLower(strings.TrimSpace(platform)),
	)
	snap, err := scanSnapshot(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("analytics: latest: %w", err)
	}
	return &snap, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanSnapshot(row rowScanner) (Snapshot, error) {
	var (
		snap          Snapshot
		capturedAtStr string
		periodRaw     string
		mediaRaw      string
	)
	if err := row.Scan(
		&snap.ID,
		&snap.PrincipalID,
		&snap.AccountID,
		&snap.Platform,
		&capturedAtStr,
		&snap.FollowersCount,
		&snap.MediaCount,
		&periodRaw,
		&mediaRaw,
	); err != nil {
		return Snapshot{}, err
	}

	snap.CapturedAt = parseSnapshotTime(capturedAtStr)

	snap.PeriodMetrics = map[string]int{}
	if strings.TrimSpace(periodRaw) != "" {
		if err := json.Unmarshal([]byte(periodRaw), &snap.PeriodMetrics); err != nil {
			return Snapshot{}, fmt.Errorf("analytics: unmarshal period_metrics for %s: %w", snap.ID, err)
		}
	}

	snap.MediaMetrics = []MediaMetric{}
	if strings.TrimSpace(mediaRaw) != "" {
		if err := json.Unmarshal([]byte(mediaRaw), &snap.MediaMetrics); err != nil {
			return Snapshot{}, fmt.Errorf("analytics: unmarshal media_metrics for %s: %w", snap.ID, err)
		}
	}

	return snap, nil
}

func validateScope(principalID, accountID, platform string) error {
	if strings.TrimSpace(principalID) == "" {
		return errs.InvalidArgument("principal_id", "principal_id is required")
	}
	if strings.TrimSpace(accountID) == "" {
		return errs.InvalidArgument("account_id", "account_id is required")
	}
	p := strings.ToLower(strings.TrimSpace(platform))
	if !isValidPlatform(p) {
		return errs.InvalidArgument("platform", fmt.Sprintf("unsupported platform %q; allowed: threads, instagram", platform))
	}
	return nil
}

func formatSnapshotTime(t time.Time) string {
	return t.UTC().Format(snapshotTimeLayout)
}

func parseSnapshotTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{snapshotTimeLayout, time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}
