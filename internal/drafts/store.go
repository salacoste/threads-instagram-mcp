package drafts

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// StoreOption configures a Store.
type StoreOption func(*Store)

// WithClock overrides the clock used by Store for timestamps and IDs.
func WithClock(c clock.Clock) StoreOption {
	return func(s *Store) {
		if c != nil {
			s.clk = c
		}
	}
}

// WithIDGen overrides the ID generator used by Store.
func WithIDGen(g idgen.IDGen) StoreOption {
	return func(s *Store) {
		if g != nil {
			s.ids = g
		}
	}
}

// Store persists principal-scoped local drafts in SQLite WAL or PostgreSQL 17.
type Store struct {
	db  *store.DB
	clk clock.Clock
	ids idgen.IDGen
}

// NewStore constructs a Store backed by db.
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
	if s.ids == nil {
		s.ids = idgen.NewULID(s.clk, nil)
	}
	return s
}

func (s *Store) now() time.Time {
	if s != nil && s.clk != nil {
		return s.clk.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Store) checkReady() error {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return errs.New(errs.CodeInternal, "drafts store is not initialized")
	}
	return nil
}

// Save creates a new draft when d.ID is empty, or updates an existing draft owned by
// d.PrincipalID. Cross-principal updates return errs.CodeNotFound.
func (s *Store) Save(ctx context.Context, d Draft) (Draft, error) {
	if err := s.checkReady(); err != nil {
		return Draft{}, err
	}
	principalID := strings.TrimSpace(d.PrincipalID)
	if principalID == "" {
		return Draft{}, errs.InvalidArgument("principal_id", "principal_id is required")
	}

	now := s.now()
	nowStr := now.Format(sortableTimeLayout)
	draftID := strings.TrimSpace(d.ID)

	if draftID == "" {
		if !ValidPlatform(d.Platform) {
			return Draft{}, errs.InvalidArgument("platform", "platform must be 'threads' or 'instagram'")
		}
		status := d.Status
		if status == "" {
			status = StatusIdea
		}
		if !ValidSaveStatus(status) {
			return Draft{}, errs.InvalidArgument("status", "status must be 'idea' or 'ready'")
		}
		if err := ValidateMetadata(d.Title, d.Tags, d.Notes, d.TargetScheduleAt); err != nil {
			return Draft{}, err
		}

		payload := bytes.TrimSpace(d.Payload)
		if len(payload) == 0 || bytes.Equal(payload, []byte("null")) {
			payload = json.RawMessage(`{}`)
		}
		if err := ValidatePayloadNoSecrets(payload); err != nil {
			return Draft{}, err
		}

		tags := normalizeTags(d.Tags)
		tagsBytes, err := json.Marshal(tags)
		if err != nil {
			return Draft{}, fmt.Errorf("drafts: marshal tags: %w", err)
		}

		sched := strings.TrimSpace(d.TargetScheduleAt)
		if sched != "" {
			t, err := parseRFC3339(sched)
			if err != nil {
				return Draft{}, errs.InvalidArgument("target_schedule_at", "target_schedule_at must be a valid RFC 3339 timestamp")
			}
			sched = t.UTC().Format(time.RFC3339)
		}

		newID := s.ids.New("dft")
		account := strings.TrimSpace(d.Account)

		_, err = s.db.SQL().ExecContext(ctx, `
INSERT INTO drafts (
    id, principal_id, platform, account, status, title,
    payload_json, tags_json, notes, target_schedule_at, promoted_op_id,
    created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?)`,
			newID, principalID, string(d.Platform), account, string(status), d.Title,
			string(payload), string(tagsBytes), d.Notes, sched,
			nowStr, nowStr,
		)
		if err != nil {
			return Draft{}, fmt.Errorf("drafts: insert draft: %w", err)
		}

		return Draft{
			ID:               newID,
			PrincipalID:      principalID,
			Platform:         d.Platform,
			Account:          account,
			Status:           status,
			Title:            d.Title,
			Payload:          append(json.RawMessage(nil), payload...),
			Tags:             tags,
			Notes:            d.Notes,
			TargetScheduleAt: sched,
			CreatedAt:        now,
			UpdatedAt:        now,
		}, nil
	}

	// Update path: enforce strict principal ownership.
	existing, err := s.Get(ctx, principalID, draftID)
	if err != nil {
		return Draft{}, err
	}

	platform := d.Platform
	if platform == "" {
		platform = existing.Platform
	}
	if !ValidPlatform(platform) {
		return Draft{}, errs.InvalidArgument("platform", "platform must be 'threads' or 'instagram'")
	}

	status := d.Status
	if status == "" {
		status = existing.Status
	}
	if !ValidStatus(status) {
		return Draft{}, errs.InvalidArgument("status", "status must be 'idea' or 'ready'")
	}

	if err := ValidateMetadata(d.Title, d.Tags, d.Notes, d.TargetScheduleAt); err != nil {
		return Draft{}, err
	}

	payload := bytes.TrimSpace(d.Payload)
	if len(payload) == 0 || bytes.Equal(payload, []byte("null")) {
		payload = existing.Payload
	}
	if err := ValidatePayloadNoSecrets(payload); err != nil {
		return Draft{}, err
	}

	tags := normalizeTags(d.Tags)
	tagsBytes, err := json.Marshal(tags)
	if err != nil {
		return Draft{}, fmt.Errorf("drafts: marshal tags: %w", err)
	}

	sched := strings.TrimSpace(d.TargetScheduleAt)
	if sched != "" {
		t, err := parseRFC3339(sched)
		if err != nil {
			return Draft{}, errs.InvalidArgument("target_schedule_at", "target_schedule_at must be a valid RFC 3339 timestamp")
		}
		sched = t.UTC().Format(time.RFC3339)
	}

	account := strings.TrimSpace(d.Account)
	res, err := s.db.SQL().ExecContext(ctx, `
UPDATE drafts
SET platform = ?, account = ?, status = ?, title = ?,
    payload_json = ?, tags_json = ?, notes = ?, target_schedule_at = ?,
    updated_at = ?
WHERE id = ? AND principal_id = ?`,
		string(platform), account, string(status), d.Title,
		string(payload), string(tagsBytes), d.Notes, sched,
		nowStr, draftID, principalID,
	)
	if err != nil {
		return Draft{}, fmt.Errorf("drafts: update draft: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return Draft{}, fmt.Errorf("drafts: update rows affected: %w", err)
	}
	if affected == 0 {
		return Draft{}, errs.New(errs.CodeNotFound, "draft not found", errs.WithDetails{"draft_id": draftID})
	}

	existing.Platform = platform
	existing.Account = account
	existing.Status = status
	existing.Title = d.Title
	existing.Payload = append(json.RawMessage(nil), payload...)
	existing.Tags = tags
	existing.Notes = d.Notes
	existing.TargetScheduleAt = sched
	existing.UpdatedAt = now
	return existing, nil
}

// Get fetches one draft strictly scoped to principalID. Missing or foreign drafts
// return errs.CodeNotFound.
func (s *Store) Get(ctx context.Context, principalID, draftID string) (Draft, error) {
	if err := s.checkReady(); err != nil {
		return Draft{}, err
	}
	principalID = strings.TrimSpace(principalID)
	draftID = strings.TrimSpace(draftID)
	if principalID == "" {
		return Draft{}, errs.InvalidArgument("principal_id", "principal_id is required")
	}
	if draftID == "" {
		return Draft{}, errs.InvalidArgument("id", "draft id is required")
	}

	row := s.db.SQL().QueryRowContext(ctx, `
SELECT id, principal_id, platform, account, status, title,
       payload_json, tags_json, notes, target_schedule_at, promoted_op_id,
       created_at, updated_at
FROM drafts
WHERE id = ? AND principal_id = ?`,
		draftID, principalID,
	)
	d, err := scanDraftRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Draft{}, errs.New(errs.CodeNotFound, "draft not found", errs.WithDetails{"draft_id": draftID})
	}
	if err != nil {
		return Draft{}, fmt.Errorf("drafts: get draft: %w", err)
	}
	return d, nil
}

type cursorToken struct {
	UpdatedAt string `json:"updated_at"`
	ID        string `json:"id"`
}

func encodeCursor(updatedAt time.Time, id string) (string, error) {
	b, err := json.Marshal(cursorToken{
		UpdatedAt: updatedAt.UTC().Format(sortableTimeLayout),
		ID:        id,
	})
	if err != nil {
		return "", fmt.Errorf("drafts: encode cursor: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func decodeCursor(raw string) (cursorToken, error) {
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return cursorToken{}, errs.InvalidArgument("cursor", "invalid cursor encoding")
	}
	var tok cursorToken
	if err := json.Unmarshal(b, &tok); err != nil {
		return cursorToken{}, errs.InvalidArgument("cursor", "invalid cursor payload")
	}
	if tok.UpdatedAt == "" || tok.ID == "" {
		return cursorToken{}, errs.InvalidArgument("cursor", "incomplete cursor")
	}
	if _, err := parseStoredTime(tok.UpdatedAt); err != nil {
		return cursorToken{}, errs.InvalidArgument("cursor", "invalid cursor timestamp")
	}
	return tok, nil
}

// List returns a newest-first page of drafts strictly scoped to q.PrincipalID.
func (s *Store) List(ctx context.Context, q ListQuery) (ListPage, error) {
	if err := s.checkReady(); err != nil {
		return ListPage{}, err
	}
	principalID := strings.TrimSpace(q.PrincipalID)
	if principalID == "" {
		return ListPage{}, errs.InvalidArgument("principal_id", "principal_id is required")
	}

	limit := q.Limit
	if limit == 0 {
		limit = DefaultLimit
	}
	if limit < 0 || limit > MaxLimit {
		return ListPage{}, errs.InvalidArgument("limit", fmt.Sprintf("limit must be between 1 and %d", MaxLimit))
	}

	if q.Platform != "" && !ValidPlatform(q.Platform) {
		return ListPage{}, errs.InvalidArgument("platform", "platform must be 'threads' or 'instagram'")
	}
	if q.Status != "" && !ValidStatus(q.Status) {
		return ListPage{}, errs.InvalidArgument("status", "status must be 'idea', 'ready', or 'promoted'")
	}

	var (
		where = []string{"principal_id = ?"}
		args  = []any{principalID}
	)
	if q.Platform != "" {
		where = append(where, "platform = ?")
		args = append(args, string(q.Platform))
	}
	if q.Status != "" {
		where = append(where, "status = ?")
		args = append(args, string(q.Status))
	}
	if acct := strings.TrimSpace(q.Account); acct != "" {
		where = append(where, "account = ?")
		args = append(args, acct)
	}
	if q.Cursor != "" {
		tok, err := decodeCursor(q.Cursor)
		if err != nil {
			return ListPage{}, err
		}
		where = append(where, "(updated_at < ? OR (updated_at = ? AND id < ?))")
		args = append(args, tok.UpdatedAt, tok.UpdatedAt, tok.ID)
	}

	tagFilter := strings.TrimSpace(q.Tag)

	query := `
SELECT id, principal_id, platform, account, status, title,
       payload_json, tags_json, notes, target_schedule_at, promoted_op_id,
       created_at, updated_at
FROM drafts
WHERE ` + strings.Join(where, " AND ") + `
ORDER BY updated_at DESC, id DESC`

	if tagFilter == "" {
		query += "\nLIMIT ?"
		args = append(args, limit+1)
	}

	rows, err := s.db.SQL().QueryContext(ctx, query, args...)
	if err != nil {
		return ListPage{}, fmt.Errorf("drafts: list drafts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]Draft, 0, limit)
	for rows.Next() {
		d, err := scanDraftRow(rows)
		if err != nil {
			return ListPage{}, fmt.Errorf("drafts: scan draft: %w", err)
		}
		if tagFilter != "" && !hasTag(d.Tags, tagFilter) {
			continue
		}
		items = append(items, d)
		if len(items) > limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return ListPage{}, fmt.Errorf("drafts: iterate drafts: %w", err)
	}

	var nextCursor string
	if len(items) > limit {
		items = items[:limit]
		last := items[len(items)-1]
		cur, err := encodeCursor(last.UpdatedAt, last.ID)
		if err != nil {
			return ListPage{}, err
		}
		nextCursor = cur
	}

	return ListPage{
		Drafts:     items,
		NextCursor: nextCursor,
	}, nil
}

func hasTag(tags []string, want string) bool {
	for _, t := range tags {
		if t == want {
			return true
		}
	}
	return false
}

// Delete removes one draft owned by principalID. Deleting a nonexistent or foreign
// draft is idempotent and returns Deleted=false with nil error.
func (s *Store) Delete(ctx context.Context, principalID, draftID string) (DeleteResult, error) {
	if err := s.checkReady(); err != nil {
		return DeleteResult{}, err
	}
	principalID = strings.TrimSpace(principalID)
	draftID = strings.TrimSpace(draftID)
	if principalID == "" {
		return DeleteResult{}, errs.InvalidArgument("principal_id", "principal_id is required")
	}
	if draftID == "" {
		return DeleteResult{}, errs.InvalidArgument("id", "draft id is required")
	}

	res, err := s.db.SQL().ExecContext(ctx, `
DELETE FROM drafts
WHERE id = ? AND principal_id = ?`,
		draftID, principalID,
	)
	if err != nil {
		return DeleteResult{}, fmt.Errorf("drafts: delete draft: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return DeleteResult{}, fmt.Errorf("drafts: delete rows affected: %w", err)
	}
	return DeleteResult{
		DraftID: draftID,
		Deleted: affected > 0,
	}, nil
}

// MarkPromoted marks a principal-owned draft as promoted and links promoted_op_id.
func (s *Store) MarkPromoted(ctx context.Context, principalID, draftID, opID string) (Draft, error) {
	if err := s.checkReady(); err != nil {
		return Draft{}, err
	}
	principalID = strings.TrimSpace(principalID)
	draftID = strings.TrimSpace(draftID)
	opID = strings.TrimSpace(opID)
	if principalID == "" {
		return Draft{}, errs.InvalidArgument("principal_id", "principal_id is required")
	}
	if draftID == "" {
		return Draft{}, errs.InvalidArgument("id", "draft id is required")
	}
	if opID == "" {
		return Draft{}, errs.InvalidArgument("op_id", "op_id is required")
	}

	nowStr := s.now().Format(sortableTimeLayout)
	res, err := s.db.SQL().ExecContext(ctx, `
UPDATE drafts
SET status = ?, promoted_op_id = ?, updated_at = ?
WHERE id = ? AND principal_id = ?`,
		string(StatusPromoted), opID, nowStr, draftID, principalID,
	)
	if err != nil {
		return Draft{}, fmt.Errorf("drafts: mark promoted: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return Draft{}, fmt.Errorf("drafts: mark promoted rows affected: %w", err)
	}
	if affected == 0 {
		return Draft{}, errs.New(errs.CodeNotFound, "draft not found", errs.WithDetails{"draft_id": draftID})
	}
	return s.Get(ctx, principalID, draftID)
}

type timedRecentText struct {
	entry     RecentText
	updatedAt string
}

// RecentTexts returns up to limit (default 50) recent texts from local drafts and
// operations owned by principalID, excluding excludeDraftID.
func (s *Store) RecentTexts(ctx context.Context, principalID, excludeDraftID string, limit int) ([]RecentText, error) {
	if err := s.checkReady(); err != nil {
		return nil, err
	}
	principalID = strings.TrimSpace(principalID)
	if principalID == "" {
		return nil, errs.InvalidArgument("principal_id", "principal_id is required")
	}
	if limit <= 0 {
		limit = DefaultRecentTextsLimit
	}
	excludeDraftID = strings.TrimSpace(excludeDraftID)

	collected := make([]timedRecentText, 0, limit)

	// 1. Recent drafts for this principal.
	draftRows, err := s.db.SQL().QueryContext(ctx, `
SELECT id, payload_json, updated_at
FROM drafts
WHERE principal_id = ? AND id <> ?
ORDER BY updated_at DESC, id DESC
LIMIT ?`,
		principalID, excludeDraftID, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("drafts: query recent draft texts: %w", err)
	}
	defer func() { _ = draftRows.Close() }()

	for draftRows.Next() {
		var id, payloadJSON, updatedAt string
		if err := draftRows.Scan(&id, &payloadJSON, &updatedAt); err != nil {
			return nil, fmt.Errorf("drafts: scan recent draft text: %w", err)
		}
		txt := extractTextFromJSON(json.RawMessage(payloadJSON))
		if strings.TrimSpace(txt) == "" {
			continue
		}
		collected = append(collected, timedRecentText{
			entry: RecentText{
				ID:     id,
				Source: "draft",
				Text:   txt,
			},
			updatedAt: updatedAt,
		})
	}
	if err := draftRows.Err(); err != nil {
		return nil, fmt.Errorf("drafts: iterate recent draft texts: %w", err)
	}

	// 2. Recent operations (intent_json) for this principal.
	opRows, err := s.db.SQL().QueryContext(ctx, `
SELECT id, intent_json, updated_at
FROM operations
WHERE principal_id = ?
ORDER BY updated_at DESC, id DESC
LIMIT ?`,
		principalID, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("drafts: query recent operation texts: %w", err)
	}
	defer func() { _ = opRows.Close() }()

	for opRows.Next() {
		var id, intentJSON, updatedAt string
		if err := opRows.Scan(&id, &intentJSON, &updatedAt); err != nil {
			return nil, fmt.Errorf("drafts: scan recent operation text: %w", err)
		}
		txt := extractTextFromJSON(json.RawMessage(intentJSON))
		if strings.TrimSpace(txt) == "" {
			continue
		}
		collected = append(collected, timedRecentText{
			entry: RecentText{
				ID:     id,
				Source: "operation",
				Text:   txt,
			},
			updatedAt: updatedAt,
		})
	}
	if err := opRows.Err(); err != nil {
		return nil, fmt.Errorf("drafts: iterate recent operation texts: %w", err)
	}

	sort.SliceStable(collected, func(i, j int) bool {
		if collected[i].updatedAt != collected[j].updatedAt {
			return collected[i].updatedAt > collected[j].updatedAt
		}
		return collected[i].entry.ID > collected[j].entry.ID
	})

	if len(collected) > limit {
		collected = collected[:limit]
	}
	out := make([]RecentText, len(collected))
	for i, c := range collected {
		out[i] = c.entry
	}
	return out, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanDraftRow(sc rowScanner) (Draft, error) {
	var (
		d            Draft
		platformStr  string
		statusStr    string
		payloadJSON  string
		tagsJSON     string
		createdAtStr string
		updatedAtStr string
	)
	err := sc.Scan(
		&d.ID,
		&d.PrincipalID,
		&platformStr,
		&d.Account,
		&statusStr,
		&d.Title,
		&payloadJSON,
		&tagsJSON,
		&d.Notes,
		&d.TargetScheduleAt,
		&d.PromotedOpID,
		&createdAtStr,
		&updatedAtStr,
	)
	if err != nil {
		return Draft{}, err
	}
	createdAt, err := parseStoredTime(createdAtStr)
	if err != nil {
		return Draft{}, err
	}
	updatedAt, err := parseStoredTime(updatedAtStr)
	if err != nil {
		return Draft{}, err
	}

	var tags []string
	if strings.TrimSpace(tagsJSON) != "" {
		_ = json.Unmarshal([]byte(tagsJSON), &tags)
	}
	if tags == nil {
		tags = []string{}
	}

	d.Platform = Platform(platformStr)
	d.Status = Status(statusStr)
	d.Payload = json.RawMessage(payloadJSON)
	d.Tags = tags
	d.CreatedAt = createdAt
	d.UpdatedAt = updatedAt
	return d, nil
}

func extractTextFromJSON(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var obj struct {
		Text           string `json:"text"`
		Caption        string `json:"caption"`
		TextAttachment *struct {
			Plaintext string `json:"plaintext"`
		} `json:"text_attachment"`
		Links []struct {
			Text string `json:"text"`
		} `json:"links"`
	}
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return ""
	}
	var parts []string
	if t := strings.TrimSpace(obj.Text); t != "" {
		parts = append(parts, t)
	}
	if c := strings.TrimSpace(obj.Caption); c != "" {
		parts = append(parts, c)
	}
	if obj.TextAttachment != nil {
		if pt := strings.TrimSpace(obj.TextAttachment.Plaintext); pt != "" {
			parts = append(parts, pt)
		}
	}
	for _, link := range obj.Links {
		if lt := strings.TrimSpace(link.Text); lt != "" {
			parts = append(parts, lt)
		}
	}
	return strings.Join(parts, "\n")
}
