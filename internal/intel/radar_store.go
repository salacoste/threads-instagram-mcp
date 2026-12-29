package intel

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

const (
	// RadarKindIGHashtag identifies an Instagram hashtag trend radar.
	RadarKindIGHashtag = "ig_hashtag"
	// RadarKindThreadsKeyword identifies a Threads keyword search trend radar.
	RadarKindThreadsKeyword = "threads_keyword"

	// RadarSearchModeTop queries top/popular posts.
	RadarSearchModeTop = "top"
	// RadarSearchModeRecent queries recent posts.
	RadarSearchModeRecent = "recent"

	// Trend radar cadence, cap, and item retention constants.
	DefaultRadarPollIntervalHours = 24
	MinRadarPollIntervalHours     = 6
	MaxRadarPollIntervalHours     = 168
	MaxActiveRadarsPerPrincipal   = 25
	MaxRadarQueryRunes            = 100
	DefaultRadarItemsTTL          = 30 * 24 * time.Hour
)

// RadarPostItem is one normalized post sample captured by a TrendRadar poll.
type RadarPostItem struct {
	ID               string    `json:"id"`
	Platform         string    `json:"platform"`
	MediaType        string    `json:"media_type,omitempty"`
	MediaProductType string    `json:"media_product_type,omitempty"`
	Caption          string    `json:"caption,omitempty"`
	Permalink        string    `json:"permalink,omitempty"`
	Username         string    `json:"username,omitempty"`
	Timestamp        time.Time `json:"timestamp,omitempty"`
	LikeCount        *int      `json:"like_count,omitempty"`
	CommentsCount    *int      `json:"comments_count,omitempty"`
	SourceMode       string    `json:"source_mode,omitempty"` // "top" | "recent"
}

// TrendRadar represents one principal-scoped trend radar row in trend_radars.
type TrendRadar struct {
	ID                 string              `json:"id"`
	PrincipalID        string              `json:"principal_id"`
	AccountID          string              `json:"account_id"`
	Platform           string              `json:"platform"`
	Kind               string              `json:"kind"`
	Query              string              `json:"query"`
	SearchMode         string              `json:"search_mode"`
	PollIntervalHours  int                 `json:"poll_interval_hours"`
	Status             string              `json:"status"`
	ResolvedHashtagID  string              `json:"resolved_hashtag_id,omitempty"`
	ResolvedHashtagAt  time.Time           `json:"resolved_hashtag_at,omitempty"`
	LastPolledAt       time.Time           `json:"last_polled_at,omitempty"`
	LastSummary        *RadarReportSummary `json:"last_summary,omitempty"`
	LastItems          []RadarPostItem     `json:"last_items,omitempty"`
	LastItemsUpdatedAt time.Time           `json:"last_items_updated_at,omitempty"`
	CreatedAt          time.Time           `json:"created_at"`
	UpdatedAt          time.Time           `json:"updated_at"`
}

// ListRadarsQuery filters trend radars for a principal.
type ListRadarsQuery struct {
	PrincipalID string
	Platform    string
	Kind        string
	Status      string
	AccountID   string
}

// NormalizeRadarHashtag strips a leading '#', applies Unicode NFC normalization and lowercasing,
// and rejects whitespace, control characters, zero-width spoofing runes, and embedded '#'.
func NormalizeRadarHashtag(raw string) (string, error) {
	if !utf8.ValidString(raw) {
		return "", errs.InvalidArgument("query", "hashtag query must be valid UTF-8")
	}
	s := strings.TrimPrefix(strings.TrimSpace(raw), "#")
	if s == "" {
		return "", errs.InvalidArgument("query", "hashtag query is required")
	}
	for _, r := range s {
		if unicode.IsSpace(r) {
			return "", errs.InvalidArgument("query", "hashtag must not contain whitespace")
		}
		if unicode.IsControl(r) || (r >= 0x200B && r <= 0x200F) || r == 0xFEFF || r == 0x2060 || r == 0x00AD || unicode.Is(unicode.Cf, r) {
			return "", errs.InvalidArgument("query", "hashtag must not contain control or invisible characters")
		}
		if r == '#' {
			return "", errs.InvalidArgument("query", "hashtag must not contain embedded '#' characters")
		}
	}
	normalized := norm.NFC.String(strings.ToLower(norm.NFC.String(s)))
	if normalized == "" {
		return "", errs.InvalidArgument("query", "hashtag query is required")
	}
	if utf8.RuneCountInString(normalized) > MaxRadarQueryRunes {
		return "", errs.InvalidArgument("query", fmt.Sprintf("hashtag exceeds maximum length of %d characters", MaxRadarQueryRunes))
	}
	return normalized, nil
}

// NormalizeRadarQuery normalizes and validates a radar query based on kind.
func NormalizeRadarQuery(kind, raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case RadarKindIGHashtag:
		return NormalizeRadarHashtag(raw)
	case RadarKindThreadsKeyword:
		if !utf8.ValidString(raw) {
			return "", errs.InvalidArgument("query", "keyword query must be valid UTF-8")
		}
		q := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
		if q == "" {
			return "", errs.InvalidArgument("query", "keyword query is required")
		}
		if utf8.RuneCountInString(q) > MaxRadarQueryRunes {
			return "", errs.InvalidArgument("query", fmt.Sprintf("query exceeds maximum length of %d characters", MaxRadarQueryRunes))
		}
		return norm.NFC.String(q), nil
	default:
		return "", errs.InvalidArgument("kind", fmt.Sprintf("unsupported radar kind %q; allowed: ig_hashtag, threads_keyword", kind))
	}
}

// AddRadar creates a new active trend radar for principal_id.
func (s *Store) AddRadar(ctx context.Context, r TrendRadar) (TrendRadar, error) {
	if err := s.checkDB(); err != nil {
		return TrendRadar{}, err
	}
	r.PrincipalID = strings.TrimSpace(r.PrincipalID)
	if r.PrincipalID == "" {
		return TrendRadar{}, errs.InvalidArgument("principal_id", "principal_id is required")
	}
	r.AccountID = strings.TrimSpace(r.AccountID)
	if r.AccountID == "" {
		return TrendRadar{}, errs.InvalidArgument("account_id", "account_id is required")
	}
	r.Platform = strings.ToLower(strings.TrimSpace(r.Platform))
	r.Kind = strings.ToLower(strings.TrimSpace(r.Kind))

	if r.Kind == "" {
		switch r.Platform {
		case PlatformInstagram:
			r.Kind = RadarKindIGHashtag
		case PlatformThreads:
			r.Kind = RadarKindThreadsKeyword
		}
	}
	if r.Platform == "" {
		switch r.Kind {
		case RadarKindIGHashtag:
			r.Platform = PlatformInstagram
		case RadarKindThreadsKeyword:
			r.Platform = PlatformThreads
		}
	}

	if !ValidPlatform(r.Platform) {
		return TrendRadar{}, errs.InvalidArgument("platform", "platform must be instagram or threads")
	}
	if r.Platform == PlatformInstagram && r.Kind != RadarKindIGHashtag {
		return TrendRadar{}, errs.InvalidArgument("kind", "instagram radars must use kind=ig_hashtag")
	}
	if r.Platform == PlatformThreads && r.Kind != RadarKindThreadsKeyword {
		return TrendRadar{}, errs.InvalidArgument("kind", "threads radars must use kind=threads_keyword")
	}

	normQ, err := NormalizeRadarQuery(r.Kind, r.Query)
	if err != nil {
		return TrendRadar{}, err
	}
	r.Query = normQ

	mode := strings.ToLower(strings.TrimSpace(r.SearchMode))
	if mode == "" {
		mode = RadarSearchModeTop
	}
	if mode != RadarSearchModeTop && mode != RadarSearchModeRecent {
		return TrendRadar{}, errs.InvalidArgument("search_mode", "search_mode must be top or recent")
	}
	r.SearchMode = mode

	if r.PollIntervalHours == 0 {
		r.PollIntervalHours = DefaultRadarPollIntervalHours
	}
	if r.PollIntervalHours < MinRadarPollIntervalHours || r.PollIntervalHours > MaxRadarPollIntervalHours {
		return TrendRadar{}, errs.InvalidArgument("poll_interval_hours", fmt.Sprintf("poll_interval_hours must be between %d and %d", MinRadarPollIntervalHours, MaxRadarPollIntervalHours))
	}

	var activeCount int
	if err := s.db.SQL().QueryRowContext(ctx, `
SELECT COUNT(*)
FROM trend_radars
WHERE principal_id = ? AND status = ?`,
		r.PrincipalID, StatusActive,
	).Scan(&activeCount); err != nil {
		return TrendRadar{}, fmt.Errorf("intel: count active trend radars: %w", err)
	}
	if activeCount >= MaxActiveRadarsPerPrincipal {
		return TrendRadar{}, errs.New(
			errs.CodeQuotaExceeded,
			fmt.Sprintf("maximum of %d active trend radars per principal reached", MaxActiveRadarsPerPrincipal),
			errs.WithDetails{"limit": MaxActiveRadarsPerPrincipal, "active": activeCount},
		)
	}

	now := s.clk.Now().UTC()
	if strings.TrimSpace(r.ID) == "" {
		r.ID = s.idg.New("rad")
	}
	r.Status = StatusActive
	r.CreatedAt = now
	r.UpdatedAt = now

	_, err = s.db.SQL().ExecContext(ctx, `
INSERT INTO trend_radars (
    id, principal_id, account_id, platform, kind, query, search_mode,
    poll_interval_hours, status, resolved_hashtag_id, resolved_hashtag_at,
    last_polled_at, last_summary_json, last_items_json, last_items_updated_at,
    created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.PrincipalID, r.AccountID, r.Platform, r.Kind, r.Query, r.SearchMode,
		r.PollIntervalHours, r.Status, strings.TrimSpace(r.ResolvedHashtagID), formatTime(r.ResolvedHashtagAt),
		"", "{}", "[]", "",
		formatTime(r.CreatedAt), formatTime(r.UpdatedAt),
	)
	if err != nil {
		if isUniqueConstraintErr(err) {
			return TrendRadar{}, errs.New(
				errs.CodeConflict,
				fmt.Sprintf("trend radar for %s/%s %q already exists", r.Platform, r.Kind, r.Query),
			)
		}
		return TrendRadar{}, fmt.Errorf("intel: insert trend radar: %w", err)
	}
	return r, nil
}

// GetRadar retrieves a single trend radar scoped to principalID.
func (s *Store) GetRadar(ctx context.Context, principalID, radarID string) (TrendRadar, error) {
	if err := s.checkDB(); err != nil {
		return TrendRadar{}, err
	}
	principalID = strings.TrimSpace(principalID)
	radarID = strings.TrimSpace(radarID)
	if principalID == "" || radarID == "" {
		return TrendRadar{}, errs.InvalidArgument("radar_id", "principal_id and radar_id are required")
	}

	row := s.db.SQL().QueryRowContext(ctx, `
SELECT id, principal_id, account_id, platform, kind, query, search_mode,
       poll_interval_hours, status, resolved_hashtag_id, resolved_hashtag_at,
       last_polled_at, last_summary_json, last_items_json, last_items_updated_at,
       created_at, updated_at
FROM trend_radars
WHERE principal_id = ? AND id = ?`,
		principalID, radarID,
	)
	r, err := scanTrendRadar(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return TrendRadar{}, errs.New(errs.CodeNotFound, fmt.Sprintf("trend radar %q not found", radarID))
		}
		return TrendRadar{}, fmt.Errorf("intel: get trend radar: %w", err)
	}
	return r, nil
}

// UpdateRadarStatus transitions a principal-owned trend radar to active or paused.
func (s *Store) UpdateRadarStatus(ctx context.Context, principalID, radarID, status string) (TrendRadar, error) {
	if err := s.checkDB(); err != nil {
		return TrendRadar{}, err
	}
	st := strings.ToLower(strings.TrimSpace(status))
	if st != StatusActive && st != StatusPaused {
		return TrendRadar{}, errs.InvalidArgument("status", "status must be active or paused")
	}
	if _, err := s.GetRadar(ctx, principalID, radarID); err != nil {
		return TrendRadar{}, err
	}
	now := s.clk.Now().UTC()
	res, err := s.db.SQL().ExecContext(ctx, `
UPDATE trend_radars
SET status = ?, updated_at = ?
WHERE principal_id = ? AND id = ?`,
		st, formatTime(now), strings.TrimSpace(principalID), strings.TrimSpace(radarID),
	)
	if err != nil {
		return TrendRadar{}, fmt.Errorf("intel: update trend radar status: %w", err)
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return TrendRadar{}, errs.New(errs.CodeNotFound, fmt.Sprintf("trend radar %q not found", radarID))
	}
	return s.GetRadar(ctx, principalID, radarID)
}

// RemoveRadar deletes a principal-owned trend radar.
func (s *Store) RemoveRadar(ctx context.Context, principalID, radarID string) (bool, error) {
	if err := s.checkDB(); err != nil {
		return false, err
	}
	principalID = strings.TrimSpace(principalID)
	radarID = strings.TrimSpace(radarID)
	if principalID == "" || radarID == "" {
		return false, errs.InvalidArgument("radar_id", "principal_id and radar_id are required")
	}
	res, err := s.db.SQL().ExecContext(ctx, `
DELETE FROM trend_radars
WHERE principal_id = ? AND id = ?`,
		principalID, radarID,
	)
	if err != nil {
		return false, fmt.Errorf("intel: delete trend radar: %w", err)
	}
	affected, _ := res.RowsAffected()
	return affected > 0, nil
}

// ListRadars returns all trend radars matching q for q.PrincipalID.
func (s *Store) ListRadars(ctx context.Context, q ListRadarsQuery) ([]TrendRadar, error) {
	if err := s.checkDB(); err != nil {
		return nil, err
	}
	principalID := strings.TrimSpace(q.PrincipalID)
	if principalID == "" {
		return nil, errs.InvalidArgument("principal_id", "principal_id is required")
	}

	var (
		clauses = []string{"principal_id = ?"}
		args    = []any{principalID}
	)
	if plat := strings.ToLower(strings.TrimSpace(q.Platform)); plat != "" {
		clauses = append(clauses, "platform = ?")
		args = append(args, plat)
	}
	if kind := strings.ToLower(strings.TrimSpace(q.Kind)); kind != "" {
		clauses = append(clauses, "kind = ?")
		args = append(args, kind)
	}
	if st := strings.ToLower(strings.TrimSpace(q.Status)); st != "" {
		clauses = append(clauses, "status = ?")
		args = append(args, st)
	}
	if acct := strings.TrimSpace(q.AccountID); acct != "" {
		clauses = append(clauses, "account_id = ?")
		args = append(args, acct)
	}

	query := `
SELECT id, principal_id, account_id, platform, kind, query, search_mode,
       poll_interval_hours, status, resolved_hashtag_id, resolved_hashtag_at,
       last_polled_at, last_summary_json, last_items_json, last_items_updated_at,
       created_at, updated_at
FROM trend_radars
WHERE ` + strings.Join(clauses, " AND ") + `
ORDER BY created_at ASC, id ASC`

	rows, err := s.db.SQL().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("intel: list trend radars: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]TrendRadar, 0)
	for rows.Next() {
		r, err := scanTrendRadar(rows)
		if err != nil {
			return nil, fmt.Errorf("intel: scan trend radar: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("intel: list trend radars rows: %w", err)
	}
	return out, nil
}

// SaveRadarPollResult persists the resolved hashtag ID, deterministic summary, and recent items.
func (s *Store) SaveRadarPollResult(
	ctx context.Context,
	principalID, radarID string,
	resolvedHashtagID string,
	resolvedAt, polledAt time.Time,
	summary *RadarReportSummary,
	items []RadarPostItem,
) error {
	if err := s.checkDB(); err != nil {
		return err
	}
	if polledAt.IsZero() {
		polledAt = s.clk.Now().UTC()
	}
	polledAt = polledAt.UTC()

	summaryJSON := "{}"
	if summary != nil {
		b, err := json.Marshal(summary)
		if err != nil {
			return fmt.Errorf("intel: marshal radar summary: %w", err)
		}
		summaryJSON = string(b)
	}
	itemsJSON := "[]"
	itemsUpdatedStr := ""
	if len(items) > 0 {
		b, err := json.Marshal(items)
		if err != nil {
			return fmt.Errorf("intel: marshal radar items: %w", err)
		}
		itemsJSON = string(b)
		itemsUpdatedStr = formatTime(polledAt)
	}

	res, err := s.db.SQL().ExecContext(ctx, `
UPDATE trend_radars
SET resolved_hashtag_id = CASE WHEN ? != '' THEN ? ELSE resolved_hashtag_id END,
    resolved_hashtag_at = CASE WHEN ? != '' THEN ? ELSE resolved_hashtag_at END,
    last_polled_at = ?,
    last_summary_json = ?,
    last_items_json = ?,
    last_items_updated_at = ?,
    updated_at = ?
WHERE principal_id = ? AND id = ?`,
		strings.TrimSpace(resolvedHashtagID), strings.TrimSpace(resolvedHashtagID),
		formatTime(resolvedAt), formatTime(resolvedAt),
		formatTime(polledAt),
		summaryJSON,
		itemsJSON,
		itemsUpdatedStr,
		formatTime(s.clk.Now().UTC()),
		strings.TrimSpace(principalID),
		strings.TrimSpace(radarID),
	)
	if err != nil {
		return fmt.Errorf("intel: save trend radar poll result: %w", err)
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return errs.New(errs.CodeNotFound, fmt.Sprintf("trend radar %q not found", radarID))
	}
	return nil
}

// PruneStaleRadarItems scrubs last_items_json for any trend radar whose items were
// last updated strictly before cutoff (30-day text retention policy).
func (s *Store) PruneStaleRadarItems(ctx context.Context, cutoff time.Time) (int64, error) {
	if err := s.checkDB(); err != nil {
		return 0, err
	}
	if cutoff.IsZero() {
		cutoff = s.clk.Now().UTC().Add(-DefaultRadarItemsTTL)
	}
	res, err := s.db.SQL().ExecContext(ctx, `
UPDATE trend_radars
SET last_items_json = '[]',
    last_items_updated_at = '',
    updated_at = ?
WHERE last_items_updated_at != '' AND last_items_updated_at < ?`,
		formatTime(s.clk.Now().UTC()),
		formatTime(cutoff.UTC()),
	)
	if err != nil {
		return 0, fmt.Errorf("intel: prune stale radar items: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

type radarScanner interface {
	Scan(dest ...any) error
}

func scanTrendRadar(sc radarScanner) (TrendRadar, error) {
	var (
		r                  TrendRadar
		resolvedAtStr      string
		lastPolledStr      string
		lastSummaryJSON    string
		lastItemsJSON      string
		lastItemsUpdatedAt string
		createdAtStr       string
		updatedAtStr       string
	)
	err := sc.Scan(
		&r.ID,
		&r.PrincipalID,
		&r.AccountID,
		&r.Platform,
		&r.Kind,
		&r.Query,
		&r.SearchMode,
		&r.PollIntervalHours,
		&r.Status,
		&r.ResolvedHashtagID,
		&resolvedAtStr,
		&lastPolledStr,
		&lastSummaryJSON,
		&lastItemsJSON,
		&lastItemsUpdatedAt,
		&createdAtStr,
		&updatedAtStr,
	)
	if err != nil {
		return TrendRadar{}, err
	}
	r.ResolvedHashtagAt = parseTime(resolvedAtStr)
	r.LastPolledAt = parseTime(lastPolledStr)
	r.LastItemsUpdatedAt = parseTime(lastItemsUpdatedAt)
	r.CreatedAt = parseTime(createdAtStr)
	r.UpdatedAt = parseTime(updatedAtStr)

	if trimmed := strings.TrimSpace(lastSummaryJSON); trimmed != "" && trimmed != "{}" && trimmed != "null" {
		var sum RadarReportSummary
		if err := json.Unmarshal([]byte(trimmed), &sum); err == nil {
			r.LastSummary = &sum
		}
	}
	if trimmed := strings.TrimSpace(lastItemsJSON); trimmed != "" && trimmed != "[]" && trimmed != "null" {
		var items []RadarPostItem
		if err := json.Unmarshal([]byte(trimmed), &items); err == nil {
			r.LastItems = items
		}
	}
	return r, nil
}
