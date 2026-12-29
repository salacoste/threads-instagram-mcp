package intel

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// sortableTimeLayout is fixed-width UTC RFC3339Nano so lexicographical comparisons
// in both SQLite TEXT and PostgreSQL TEXT columns match chronological order.
const sortableTimeLayout = "2006-01-02T15:04:05.000000000Z"

// Store persists competitor watchlists, longitudinal snapshots, and swipe-file
// inspiration items across SQLite WAL and PostgreSQL 17 with strict principal_id isolation.
type Store struct {
	db       *store.DB
	clk      clock.Clock
	idg      idgen.IDGen
	auditLog AuditAppender
}

// StoreOption configures a Store.
type StoreOption func(*Store)

// WithClock overrides the clock used for timestamps and ID generation.
func WithClock(clk clock.Clock) StoreOption {
	return func(s *Store) {
		if clk != nil {
			s.clk = clk
		}
	}
}

// WithIDGen overrides the ID generator.
func WithIDGen(idg idgen.IDGen) StoreOption {
	return func(s *Store) {
		if idg != nil {
			s.idg = idg
		}
	}
}

// WithAudit attaches an append-only audit log for redacted watchlist lifecycle entries.
func WithAudit(a AuditAppender) StoreOption {
	return func(s *Store) {
		s.auditLog = a
	}
}

// NewStore builds a Store backed by db.
func NewStore(db *store.DB, opts ...StoreOption) *Store {
	s := &Store{
		db:  db,
		clk: clock.Real{},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	if s.idg == nil {
		s.idg = idgen.NewULID(s.clk, rand.Reader)
	}
	return s
}

func (s *Store) checkDB() error {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return errs.New(errs.CodeInternal, "intel store is not initialized")
	}
	return nil
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(sortableTimeLayout)
}

func parseTime(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func isUniqueConstraintErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique") || strings.Contains(msg, "duplicate key")
}

func normalizeTags(tags []string) ([]string, error) {
	if len(tags) == 0 {
		return []string{}, nil
	}
	seen := make(map[string]bool, len(tags))
	out := make([]string, 0, len(tags))
	for _, raw := range tags {
		t := strings.ToLower(strings.TrimSpace(raw))
		if t == "" {
			continue
		}
		if len(t) > 64 {
			return nil, errs.InvalidArgument("tags", "each tag must be at most 64 characters")
		}
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	if len(out) > MaxInspirationTag {
		return nil, errs.InvalidArgument("tags", fmt.Sprintf("at most %d tags are allowed", MaxInspirationTag))
	}
	return out, nil
}

// ---- Watchlist CRUD ------------------------------------------------------------------

// AddWatchlist creates a new active competitor watchlist entry for principal_id.
// Enforces ^[a-z0-9._]{1,30}$ (stripping leading '@') and max 25 active watchlists per principal.
func (s *Store) AddWatchlist(ctx context.Context, w Watchlist) (Watchlist, error) {
	if err := s.checkDB(); err != nil {
		return Watchlist{}, err
	}
	principalID := strings.TrimSpace(w.PrincipalID)
	if principalID == "" {
		return Watchlist{}, errs.InvalidArgument("principal_id", "principal_id is required")
	}
	accountID := strings.TrimSpace(w.AccountID)
	if accountID == "" {
		return Watchlist{}, errs.InvalidArgument("account_id", "account_id is required")
	}
	platform := strings.ToLower(strings.TrimSpace(w.Platform))
	if !ValidPlatform(platform) {
		return Watchlist{}, errs.InvalidArgument("platform", fmt.Sprintf("unsupported platform %q; allowed: instagram, threads", w.Platform))
	}
	username, err := NormalizeUsername(w.TargetUsername)
	if err != nil {
		return Watchlist{}, err
	}
	cadence := w.CadenceHours
	if cadence == 0 {
		cadence = DefaultCadenceHours
	}
	if cadence < MinCadenceHours || cadence > MaxCadenceHours {
		return Watchlist{}, errs.InvalidArgument("cadence_hours", fmt.Sprintf("cadence_hours must be between %d and %d", MinCadenceHours, MaxCadenceHours))
	}

	var activeCount int
	if err := s.db.SQL().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM competitor_watchlists WHERE principal_id = ? AND status = ?`,
		principalID, StatusActive,
	).Scan(&activeCount); err != nil {
		return Watchlist{}, fmt.Errorf("intel: count active watchlists: %w", err)
	}
	if activeCount >= MaxActiveWatchlistsPerPrincipal {
		return Watchlist{}, errs.New(
			errs.CodePolicyViolation,
			fmt.Sprintf("maximum of %d active competitor watchlists reached for this principal", MaxActiveWatchlistsPerPrincipal),
			errs.WithDetails{
				"active_count": activeCount,
				"limit":        MaxActiveWatchlistsPerPrincipal,
			},
			errs.WithHint("Pause or remove an existing watchlist before adding a new competitor."),
		)
	}

	now := s.clk.Now().UTC()
	id := strings.TrimSpace(w.ID)
	if id == "" {
		id = s.idg.New("wl")
	}
	nextSync := w.NextSyncAt
	if nextSync.IsZero() {
		nextSync = now
	}
	created := Watchlist{
		ID:             id,
		PrincipalID:    principalID,
		AccountID:      accountID,
		Platform:       platform,
		TargetUsername: username,
		Status:         StatusActive,
		CadenceHours:   cadence,
		NextSyncAt:     nextSync.UTC(),
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	_, err = s.db.SQL().ExecContext(ctx, `
INSERT INTO competitor_watchlists (
    id, principal_id, account_id, platform, target_username,
    status, cadence_hours, last_synced_at, next_sync_at, last_error,
    created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		created.ID, created.PrincipalID, created.AccountID, created.Platform, created.TargetUsername,
		created.Status, created.CadenceHours, "", formatTime(created.NextSyncAt), "",
		formatTime(created.CreatedAt), formatTime(created.UpdatedAt),
	)
	if err != nil {
		if isUniqueConstraintErr(err) {
			return Watchlist{}, errs.New(
				errs.CodeConflict,
				fmt.Sprintf("watchlist for @%s on %s already exists", username, platform),
				errs.WithDetails{"platform": platform, "target_username": username},
			)
		}
		return Watchlist{}, fmt.Errorf("intel: insert watchlist: %w", err)
	}

	s.appendAudit(ctx, now, principalID, ActWatchlistAdd, created.ID, map[string]any{
		"watchlist_id": created.ID,
		"platform":     created.Platform,
		"account_id":   created.AccountID,
	})
	return created, nil
}

// GetWatchlist returns a single watchlist owned by principalID.
func (s *Store) GetWatchlist(ctx context.Context, principalID, id string) (Watchlist, error) {
	if err := s.checkDB(); err != nil {
		return Watchlist{}, err
	}
	principalID = strings.TrimSpace(principalID)
	id = strings.TrimSpace(id)
	if principalID == "" {
		return Watchlist{}, errs.InvalidArgument("principal_id", "principal_id is required")
	}
	if id == "" {
		return Watchlist{}, errs.InvalidArgument("watchlist_id", "watchlist_id is required")
	}

	row := s.db.SQL().QueryRowContext(ctx, `
SELECT id, principal_id, account_id, platform, target_username,
       status, cadence_hours, last_synced_at, next_sync_at, last_error,
       created_at, updated_at
FROM competitor_watchlists
WHERE principal_id = ? AND id = ?`, principalID, id)
	w, err := scanWatchlist(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Watchlist{}, errs.New(errs.CodeNotFound, fmt.Sprintf("watchlist %s not found", id))
		}
		return Watchlist{}, fmt.Errorf("intel: get watchlist: %w", err)
	}
	return w, nil
}

// PauseWatchlist transitions a principal-owned watchlist to status='paused'.
func (s *Store) PauseWatchlist(ctx context.Context, principalID, id string) (Watchlist, error) {
	if err := s.checkDB(); err != nil {
		return Watchlist{}, err
	}
	w, err := s.GetWatchlist(ctx, principalID, id)
	if err != nil {
		return Watchlist{}, err
	}
	now := s.clk.Now().UTC()
	res, err := s.db.SQL().ExecContext(ctx, `
UPDATE competitor_watchlists
SET status = ?, updated_at = ?
WHERE principal_id = ? AND id = ?`,
		StatusPaused, formatTime(now), w.PrincipalID, w.ID,
	)
	if err != nil {
		return Watchlist{}, fmt.Errorf("intel: pause watchlist: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Watchlist{}, errs.New(errs.CodeNotFound, fmt.Sprintf("watchlist %s not found", id))
	}
	w.Status = StatusPaused
	w.UpdatedAt = now
	return w, nil
}

// ResumeWatchlist transitions a principal-owned watchlist to status='active',
// enforcing the 25-active-watchlist cap.
func (s *Store) ResumeWatchlist(ctx context.Context, principalID, id string) (Watchlist, error) {
	if err := s.checkDB(); err != nil {
		return Watchlist{}, err
	}
	w, err := s.GetWatchlist(ctx, principalID, id)
	if err != nil {
		return Watchlist{}, err
	}
	if w.Status != StatusActive {
		var activeCount int
		if err := s.db.SQL().QueryRowContext(ctx,
			`SELECT COUNT(*) FROM competitor_watchlists WHERE principal_id = ? AND status = ?`,
			w.PrincipalID, StatusActive,
		).Scan(&activeCount); err != nil {
			return Watchlist{}, fmt.Errorf("intel: count active watchlists: %w", err)
		}
		if activeCount >= MaxActiveWatchlistsPerPrincipal {
			return Watchlist{}, errs.New(
				errs.CodePolicyViolation,
				fmt.Sprintf("maximum of %d active competitor watchlists reached for this principal", MaxActiveWatchlistsPerPrincipal),
				errs.WithDetails{"active_count": activeCount, "limit": MaxActiveWatchlistsPerPrincipal},
			)
		}
	}

	now := s.clk.Now().UTC()
	nextSync := w.NextSyncAt
	if nextSync.IsZero() || nextSync.Before(now) {
		nextSync = now
	}
	_, err = s.db.SQL().ExecContext(ctx, `
UPDATE competitor_watchlists
SET status = ?, last_error = '', next_sync_at = ?, updated_at = ?
WHERE principal_id = ? AND id = ?`,
		StatusActive, formatTime(nextSync), formatTime(now), w.PrincipalID, w.ID,
	)
	if err != nil {
		return Watchlist{}, fmt.Errorf("intel: resume watchlist: %w", err)
	}
	w.Status = StatusActive
	w.LastError = ""
	w.NextSyncAt = nextSync
	w.UpdatedAt = now
	return w, nil
}

// RemoveWatchlist atomically deletes a principal-owned watchlist and all child snapshots.
func (s *Store) RemoveWatchlist(ctx context.Context, principalID, id string) (bool, error) {
	if err := s.checkDB(); err != nil {
		return false, err
	}
	principalID = strings.TrimSpace(principalID)
	id = strings.TrimSpace(id)
	if principalID == "" {
		return false, errs.InvalidArgument("principal_id", "principal_id is required")
	}
	if id == "" {
		return false, errs.InvalidArgument("watchlist_id", "watchlist_id is required")
	}

	tx, err := s.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("intel: begin remove watchlist tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx,
		`DELETE FROM competitor_snapshots WHERE principal_id = ? AND watchlist_id = ?`,
		principalID, id,
	); err != nil {
		return false, fmt.Errorf("intel: delete watchlist snapshots: %w", err)
	}

	res, err := tx.ExecContext(ctx,
		`DELETE FROM competitor_watchlists WHERE principal_id = ? AND id = ?`,
		principalID, id,
	)
	if err != nil {
		return false, fmt.Errorf("intel: delete watchlist: %w", err)
	}
	affected, _ := res.RowsAffected()

	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("intel: commit remove watchlist: %w", err)
	}

	if affected > 0 {
		s.appendAudit(ctx, s.clk.Now().UTC(), principalID, ActWatchlistRemove, id, map[string]any{
			"watchlist_id": id,
		})
	}
	return affected > 0, nil
}

// PauseByAccount pauses all active watchlists bound to accountID (hook for accounts_disconnect).
func (s *Store) PauseByAccount(ctx context.Context, accountID string) (int64, error) {
	if err := s.checkDB(); err != nil {
		return 0, err
	}
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return 0, errs.InvalidArgument("account_id", "account_id is required")
	}
	now := s.clk.Now().UTC()
	res, err := s.db.SQL().ExecContext(ctx, `
UPDATE competitor_watchlists
SET status = ?, last_error = 'account_disconnected', updated_at = ?
WHERE account_id = ? AND status = ?`,
		StatusPaused, formatTime(now), accountID, StatusActive,
	)
	if err != nil {
		return 0, fmt.Errorf("intel: pause watchlists by account: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// UpdateWatchlistSyncState records the outcome of a sync attempt on a principal-owned watchlist.
func (s *Store) UpdateWatchlistSyncState(
	ctx context.Context,
	principalID, id, status, lastError string,
	lastSyncedAt, nextSyncAt time.Time,
) error {
	if err := s.checkDB(); err != nil {
		return err
	}
	now := s.clk.Now().UTC()
	_, err := s.db.SQL().ExecContext(ctx, `
UPDATE competitor_watchlists
SET status = ?, last_error = ?, last_synced_at = ?, next_sync_at = ?, updated_at = ?
WHERE principal_id = ? AND id = ?`,
		status, lastError, formatTime(lastSyncedAt), formatTime(nextSyncAt), formatTime(now),
		strings.TrimSpace(principalID), strings.TrimSpace(id),
	)
	if err != nil {
		return fmt.Errorf("intel: update watchlist sync state: %w", err)
	}
	return nil
}

// ListWatchlists returns watchlists owned by q.PrincipalID matching optional filters.
func (s *Store) ListWatchlists(ctx context.Context, q ListWatchlistsQuery) ([]Watchlist, error) {
	if err := s.checkDB(); err != nil {
		return nil, err
	}
	principalID := strings.TrimSpace(q.PrincipalID)
	if principalID == "" {
		return nil, errs.InvalidArgument("principal_id", "principal_id is required")
	}

	clauses := []string{"principal_id = ?"}
	args := []any{principalID}
	if p := strings.ToLower(strings.TrimSpace(q.Platform)); p != "" {
		if !ValidPlatform(p) {
			return nil, errs.InvalidArgument("platform", fmt.Sprintf("unsupported platform %q", q.Platform))
		}
		clauses = append(clauses, "platform = ?")
		args = append(args, p)
	}
	if st := strings.ToLower(strings.TrimSpace(q.Status)); st != "" {
		clauses = append(clauses, "status = ?")
		args = append(args, st)
	}
	if acct := strings.TrimSpace(q.AccountID); acct != "" {
		clauses = append(clauses, "account_id = ?")
		args = append(args, acct)
	}

	query := fmt.Sprintf(`
SELECT id, principal_id, account_id, platform, target_username,
       status, cadence_hours, last_synced_at, next_sync_at, last_error,
       created_at, updated_at
FROM competitor_watchlists
WHERE %s
ORDER BY created_at DESC, id DESC`, strings.Join(clauses, " AND "))

	rows, err := s.db.SQL().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("intel: list watchlists: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]Watchlist, 0)
	for rows.Next() {
		w, err := scanWatchlist(rows)
		if err != nil {
			return nil, fmt.Errorf("intel: scan watchlist: %w", err)
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("intel: iterate watchlists: %w", err)
	}
	return out, nil
}

// ListDueWatchlists returns active watchlists whose next_sync_at <= now, ordered oldest due first.
func (s *Store) ListDueWatchlists(ctx context.Context, now time.Time, limit int) ([]Watchlist, error) {
	if err := s.checkDB(); err != nil {
		return nil, err
	}
	if now.IsZero() {
		now = s.clk.Now().UTC()
	}
	if limit <= 0 || limit > MaxListLimit {
		limit = DefaultListLimit
	}

	rows, err := s.db.SQL().QueryContext(ctx, `
SELECT id, principal_id, account_id, platform, target_username,
       status, cadence_hours, last_synced_at, next_sync_at, last_error,
       created_at, updated_at
FROM competitor_watchlists
WHERE status = ? AND (next_sync_at = '' OR next_sync_at <= ?)
ORDER BY next_sync_at ASC, id ASC
LIMIT ?`, StatusActive, formatTime(now), limit)
	if err != nil {
		return nil, fmt.Errorf("intel: list due watchlists: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]Watchlist, 0)
	for rows.Next() {
		w, err := scanWatchlist(rows)
		if err != nil {
			return nil, fmt.Errorf("intel: scan due watchlist: %w", err)
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("intel: iterate due watchlists: %w", err)
	}
	return out, nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanWatchlist(sc scanner) (Watchlist, error) {
	var (
		w          Watchlist
		lastSynced string
		nextSync   string
		createdAt  string
		updatedAt  string
	)
	if err := sc.Scan(
		&w.ID, &w.PrincipalID, &w.AccountID, &w.Platform, &w.TargetUsername,
		&w.Status, &w.CadenceHours, &lastSynced, &nextSync, &w.LastError,
		&createdAt, &updatedAt,
	); err != nil {
		return Watchlist{}, err
	}
	w.LastSyncedAt = parseTime(lastSynced)
	w.NextSyncAt = parseTime(nextSync)
	w.CreatedAt = parseTime(createdAt)
	w.UpdatedAt = parseTime(updatedAt)
	return w, nil
}

// ---- Snapshots -----------------------------------------------------------------------

// InsertSnapshot persists one longitudinal competitor snapshot row.
func (s *Store) InsertSnapshot(ctx context.Context, snap Snapshot) (Snapshot, error) {
	if err := s.checkDB(); err != nil {
		return Snapshot{}, err
	}
	principalID := strings.TrimSpace(snap.PrincipalID)
	watchlistID := strings.TrimSpace(snap.WatchlistID)
	if principalID == "" {
		return Snapshot{}, errs.InvalidArgument("principal_id", "principal_id is required")
	}
	if watchlistID == "" {
		return Snapshot{}, errs.InvalidArgument("watchlist_id", "watchlist_id is required")
	}

	id := strings.TrimSpace(snap.ID)
	if id == "" {
		id = s.idg.New("csnap")
	}
	capturedAt := snap.CapturedAt
	if capturedAt.IsZero() {
		capturedAt = s.clk.Now().UTC()
	}

	metricsJSON, err := json.Marshal(snap.Metrics)
	if err != nil {
		return Snapshot{}, fmt.Errorf("intel: marshal snapshot metrics: %w", err)
	}
	profileJSON, err := json.Marshal(snap.ProfileText)
	if err != nil {
		return Snapshot{}, fmt.Errorf("intel: marshal snapshot profile_text: %w", err)
	}
	posts := snap.RecentPosts
	if posts == nil {
		posts = []RecentPost{}
	}
	postsJSON, err := json.Marshal(posts)
	if err != nil {
		return Snapshot{}, fmt.Errorf("intel: marshal snapshot recent_posts: %w", err)
	}

	_, err = s.db.SQL().ExecContext(ctx, `
INSERT INTO competitor_snapshots (
    id, watchlist_id, principal_id, captured_at,
    followers_count, media_count, metrics_json,
    profile_text_json, recent_posts_json, fallback_used, text_scrubbed_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, watchlistID, principalID, formatTime(capturedAt),
		snap.FollowersCount, snap.MediaCount, string(metricsJSON),
		string(profileJSON), string(postsJSON), boolToInt(snap.FallbackUsed), formatTime(snap.TextScrubbedAt),
	)
	if err != nil {
		return Snapshot{}, fmt.Errorf("intel: insert snapshot: %w", err)
	}

	snap.ID = id
	snap.PrincipalID = principalID
	snap.WatchlistID = watchlistID
	snap.CapturedAt = capturedAt.UTC()
	snap.RecentPosts = posts
	return snap, nil
}

// ListSnapshots returns snapshots for (principalID, watchlistID) in [since, until] ordered oldest first.
func (s *Store) ListSnapshots(ctx context.Context, principalID, watchlistID string, since, until time.Time) ([]Snapshot, error) {
	if err := s.checkDB(); err != nil {
		return nil, err
	}
	principalID = strings.TrimSpace(principalID)
	watchlistID = strings.TrimSpace(watchlistID)
	if principalID == "" {
		return nil, errs.InvalidArgument("principal_id", "principal_id is required")
	}
	if watchlistID == "" {
		return nil, errs.InvalidArgument("watchlist_id", "watchlist_id is required")
	}

	clauses := []string{"principal_id = ?", "watchlist_id = ?"}
	args := []any{principalID, watchlistID}
	if !since.IsZero() {
		clauses = append(clauses, "captured_at >= ?")
		args = append(args, formatTime(since))
	}
	if !until.IsZero() {
		clauses = append(clauses, "captured_at <= ?")
		args = append(args, formatTime(until))
	}

	query := fmt.Sprintf(`
SELECT id, watchlist_id, principal_id, captured_at,
       followers_count, media_count, metrics_json,
       profile_text_json, recent_posts_json, fallback_used, text_scrubbed_at
FROM competitor_snapshots
WHERE %s
ORDER BY captured_at ASC, id ASC`, strings.Join(clauses, " AND "))

	rows, err := s.db.SQL().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("intel: list snapshots: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]Snapshot, 0)
	for rows.Next() {
		var (
			snap         Snapshot
			capturedAt   string
			metricsRaw   string
			profileRaw   string
			postsRaw     string
			fallbackInt  int
			scrubbedAt   string
		)
		if err := rows.Scan(
			&snap.ID, &snap.WatchlistID, &snap.PrincipalID, &capturedAt,
			&snap.FollowersCount, &snap.MediaCount, &metricsRaw,
			&profileRaw, &postsRaw, &fallbackInt, &scrubbedAt,
		); err != nil {
			return nil, fmt.Errorf("intel: scan snapshot: %w", err)
		}
		snap.CapturedAt = parseTime(capturedAt)
		snap.FallbackUsed = fallbackInt != 0
		snap.TextScrubbedAt = parseTime(scrubbedAt)
		if strings.TrimSpace(metricsRaw) != "" {
			_ = json.Unmarshal([]byte(metricsRaw), &snap.Metrics)
		}
		if strings.TrimSpace(profileRaw) != "" {
			_ = json.Unmarshal([]byte(profileRaw), &snap.ProfileText)
		}
		if strings.TrimSpace(postsRaw) != "" {
			_ = json.Unmarshal([]byte(postsRaw), &snap.RecentPosts)
		}
		if snap.RecentPosts == nil {
			snap.RecentPosts = []RecentPost{}
		}
		out = append(out, snap)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("intel: iterate snapshots: %w", err)
	}
	return out, nil
}

// ---- Inspiration Swipe-File CRUD -----------------------------------------------------

// SaveInspiration inserts a new principal-scoped swipe-file item.
func (s *Store) SaveInspiration(ctx context.Context, item InspirationItem) (InspirationItem, error) {
	if err := s.checkDB(); err != nil {
		return InspirationItem{}, err
	}
	principalID := strings.TrimSpace(item.PrincipalID)
	if principalID == "" {
		return InspirationItem{}, errs.InvalidArgument("principal_id", "principal_id is required")
	}
	platform := strings.ToLower(strings.TrimSpace(item.Platform))
	if !ValidPlatform(platform) {
		return InspirationItem{}, errs.InvalidArgument("platform", fmt.Sprintf("unsupported platform %q; allowed: instagram, threads", item.Platform))
	}
	tags, err := normalizeTags(item.Tags)
	if err != nil {
		return InspirationItem{}, err
	}
	tagsJSON, err := json.Marshal(tags)
	if err != nil {
		return InspirationItem{}, fmt.Errorf("intel: marshal inspiration tags: %w", err)
	}
	meta := item.OEmbedMeta
	if meta == nil {
		meta = map[string]any{}
	}
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return InspirationItem{}, fmt.Errorf("intel: marshal oembed_meta: %w", err)
	}

	now := s.clk.Now().UTC()
	id := strings.TrimSpace(item.ID)
	if id == "" {
		id = s.idg.New("insp")
	}
	expiresAt := item.ExpiresAt
	if expiresAt.IsZero() && !item.Pinned {
		expiresAt = now.Add(DefaultInspirationTTL)
	}

	saved := InspirationItem{
		ID:             id,
		PrincipalID:    principalID,
		Platform:       platform,
		URL:            strings.TrimSpace(item.URL),
		AuthorUsername: strings.TrimSpace(item.AuthorUsername),
		Title:          item.Title,
		Notes:          item.Notes,
		Tags:           tags,
		OEmbedMeta:     meta,
		OEmbedEnriched: item.OEmbedEnriched,
		Pinned:         item.Pinned,
		ExpiresAt:      expiresAt.UTC(),
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	_, err = s.db.SQL().ExecContext(ctx, `
INSERT INTO inspiration_items (
    id, principal_id, platform, url, author_username, title, notes,
    tags_json, oembed_meta_json, oembed_enriched, pinned, expires_at,
    created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		saved.ID, saved.PrincipalID, saved.Platform, saved.URL, saved.AuthorUsername,
		saved.Title, saved.Notes, string(tagsJSON), string(metaJSON),
		boolToInt(saved.OEmbedEnriched), boolToInt(saved.Pinned), formatTime(saved.ExpiresAt),
		formatTime(saved.CreatedAt), formatTime(saved.UpdatedAt),
	)
	if err != nil {
		return InspirationItem{}, fmt.Errorf("intel: insert inspiration item: %w", err)
	}
	return saved, nil
}

// GetInspiration returns one principal-owned inspiration item or CodeNotFound.
func (s *Store) GetInspiration(ctx context.Context, principalID, id string) (InspirationItem, error) {
	if err := s.checkDB(); err != nil {
		return InspirationItem{}, err
	}
	principalID = strings.TrimSpace(principalID)
	id = strings.TrimSpace(id)
	if principalID == "" {
		return InspirationItem{}, errs.InvalidArgument("principal_id", "principal_id is required")
	}
	if id == "" {
		return InspirationItem{}, errs.InvalidArgument("id", "inspiration id is required")
	}

	row := s.db.SQL().QueryRowContext(ctx, `
SELECT id, principal_id, platform, url, author_username, title, notes,
       tags_json, oembed_meta_json, oembed_enriched, pinned, expires_at,
       created_at, updated_at
FROM inspiration_items
WHERE principal_id = ? AND id = ?`, principalID, id)
	item, err := scanInspiration(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return InspirationItem{}, errs.New(errs.CodeNotFound, fmt.Sprintf("inspiration item %s not found", id))
		}
		return InspirationItem{}, fmt.Errorf("intel: get inspiration item: %w", err)
	}
	return item, nil
}

// TagInspiration updates tags, notes, and/or pinned state on a principal-owned inspiration item.
func (s *Store) TagInspiration(
	ctx context.Context,
	principalID, id string,
	tags []string,
	notes *string,
	pinned *bool,
) (InspirationItem, error) {
	if err := s.checkDB(); err != nil {
		return InspirationItem{}, err
	}
	existing, err := s.GetInspiration(ctx, principalID, id)
	if err != nil {
		return InspirationItem{}, err
	}

	if tags != nil {
		norm, err := normalizeTags(tags)
		if err != nil {
			return InspirationItem{}, err
		}
		existing.Tags = norm
	}
	if notes != nil {
		existing.Notes = *notes
	}
	if pinned != nil {
		existing.Pinned = *pinned
	}

	tagsJSON, err := json.Marshal(existing.Tags)
	if err != nil {
		return InspirationItem{}, fmt.Errorf("intel: marshal inspiration tags: %w", err)
	}
	now := s.clk.Now().UTC()
	existing.UpdatedAt = now

	_, err = s.db.SQL().ExecContext(ctx, `
UPDATE inspiration_items
SET tags_json = ?, notes = ?, pinned = ?, updated_at = ?
WHERE principal_id = ? AND id = ?`,
		string(tagsJSON), existing.Notes, boolToInt(existing.Pinned), formatTime(now),
		existing.PrincipalID, existing.ID,
	)
	if err != nil {
		return InspirationItem{}, fmt.Errorf("intel: update inspiration item: %w", err)
	}
	return existing, nil
}

// DeleteInspiration deletes a principal-owned inspiration item idempotently.
func (s *Store) DeleteInspiration(ctx context.Context, principalID, id string) (bool, error) {
	if err := s.checkDB(); err != nil {
		return false, err
	}
	principalID = strings.TrimSpace(principalID)
	id = strings.TrimSpace(id)
	if principalID == "" {
		return false, errs.InvalidArgument("principal_id", "principal_id is required")
	}
	if id == "" {
		return false, errs.InvalidArgument("id", "inspiration id is required")
	}
	res, err := s.db.SQL().ExecContext(ctx,
		`DELETE FROM inspiration_items WHERE principal_id = ? AND id = ?`,
		principalID, id,
	)
	if err != nil {
		return false, fmt.Errorf("intel: delete inspiration item: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

type inspirationCursor struct {
	CreatedAt string `json:"c"`
	ID        string `json:"i"`
}

func encodeInspirationCursor(createdAt, id string) string {
	b, _ := json.Marshal(inspirationCursor{CreatedAt: createdAt, ID: id})
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeInspirationCursor(raw string) (inspirationCursor, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return inspirationCursor{}, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return inspirationCursor{}, errs.InvalidArgument("cursor", "invalid cursor encoding")
	}
	var c inspirationCursor
	if err := json.Unmarshal(b, &c); err != nil || c.CreatedAt == "" || c.ID == "" {
		return inspirationCursor{}, errs.InvalidArgument("cursor", "invalid cursor payload")
	}
	return c, nil
}

// ListInspirations returns a cursor-paginated slice of principal-owned inspiration items, newest first.
func (s *Store) ListInspirations(ctx context.Context, q ListInspirationsQuery) (InspirationPage, error) {
	if err := s.checkDB(); err != nil {
		return InspirationPage{}, err
	}
	principalID := strings.TrimSpace(q.PrincipalID)
	if principalID == "" {
		return InspirationPage{}, errs.InvalidArgument("principal_id", "principal_id is required")
	}
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultListLimit
	}
	if limit > MaxListLimit {
		limit = MaxListLimit
	}

	cur, err := decodeInspirationCursor(q.Cursor)
	if err != nil {
		return InspirationPage{}, err
	}

	clauses := []string{"principal_id = ?"}
	args := []any{principalID}
	if p := strings.ToLower(strings.TrimSpace(q.Platform)); p != "" {
		if !ValidPlatform(p) {
			return InspirationPage{}, errs.InvalidArgument("platform", fmt.Sprintf("unsupported platform %q", q.Platform))
		}
		clauses = append(clauses, "platform = ?")
		args = append(args, p)
	}
	if q.Pinned != nil {
		clauses = append(clauses, "pinned = ?")
		args = append(args, boolToInt(*q.Pinned))
	}
	if cur.CreatedAt != "" {
		clauses = append(clauses, "(created_at < ? OR (created_at = ? AND id < ?))")
		args = append(args, cur.CreatedAt, cur.CreatedAt, cur.ID)
	}

	wantTag := strings.ToLower(strings.TrimSpace(q.Tag))
	fetchLimit := limit + 1
	if wantTag != "" {
		// Fetch a bounded window to filter JSON tags portably across SQLite and PostgreSQL.
		fetchLimit = MaxListLimit * 4
	}
	args = append(args, fetchLimit)

	query := fmt.Sprintf(`
SELECT id, principal_id, platform, url, author_username, title, notes,
       tags_json, oembed_meta_json, oembed_enriched, pinned, expires_at,
       created_at, updated_at
FROM inspiration_items
WHERE %s
ORDER BY created_at DESC, id DESC
LIMIT ?`, strings.Join(clauses, " AND "))

	rows, err := s.db.SQL().QueryContext(ctx, query, args...)
	if err != nil {
		return InspirationPage{}, fmt.Errorf("intel: list inspiration items: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]InspirationItem, 0, limit+1)
	for rows.Next() {
		it, err := scanInspiration(rows)
		if err != nil {
			return InspirationPage{}, fmt.Errorf("intel: scan inspiration item: %w", err)
		}
		if wantTag != "" && !hasTag(it.Tags, wantTag) {
			continue
		}
		items = append(items, it)
		if len(items) > limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return InspirationPage{}, fmt.Errorf("intel: iterate inspiration items: %w", err)
	}

	var nextCursor string
	if len(items) > limit {
		items = items[:limit]
		last := items[len(items)-1]
		nextCursor = encodeInspirationCursor(formatTime(last.CreatedAt), last.ID)
	}
	return InspirationPage{Items: items, NextCursor: nextCursor}, nil
}

func hasTag(tags []string, want string) bool {
	for _, t := range tags {
		if strings.EqualFold(t, want) {
			return true
		}
	}
	return false
}

func scanInspiration(sc scanner) (InspirationItem, error) {
	var (
		it            InspirationItem
		tagsRaw       string
		metaRaw       string
		enrichedInt   int
		pinnedInt     int
		expiresAtRaw  string
		createdAtRaw  string
		updatedAtRaw  string
	)
	if err := sc.Scan(
		&it.ID, &it.PrincipalID, &it.Platform, &it.URL, &it.AuthorUsername,
		&it.Title, &it.Notes, &tagsRaw, &metaRaw,
		&enrichedInt, &pinnedInt, &expiresAtRaw, &createdAtRaw, &updatedAtRaw,
	); err != nil {
		return InspirationItem{}, err
	}
	it.OEmbedEnriched = enrichedInt != 0
	it.Pinned = pinnedInt != 0
	it.ExpiresAt = parseTime(expiresAtRaw)
	it.CreatedAt = parseTime(createdAtRaw)
	it.UpdatedAt = parseTime(updatedAtRaw)
	if strings.TrimSpace(tagsRaw) != "" {
		_ = json.Unmarshal([]byte(tagsRaw), &it.Tags)
	}
	if it.Tags == nil {
		it.Tags = []string{}
	}
	if strings.TrimSpace(metaRaw) != "" {
		_ = json.Unmarshal([]byte(metaRaw), &it.OEmbedMeta)
	}
	if it.OEmbedMeta == nil {
		it.OEmbedMeta = map[string]any{}
	}
	return it, nil
}

func (s *Store) appendAudit(ctx context.Context, at time.Time, actor, action, target string, detail map[string]any) {
	if s.auditLog == nil {
		return
	}
	_, _ = s.auditLog.Append(ctx, audit.Entry{
		At:     at,
		Actor:  actor,
		Action: action,
		Target: target,
		Detail: detail,
	})
}
