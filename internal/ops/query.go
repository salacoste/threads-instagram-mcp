package ops

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	// DefaultListLimit is the default page size for Service.List (STORY-05-08).
	DefaultListLimit = 20
	// MaxListLimit is the maximum page size for Service.List (STORY-05-08).
	MaxListLimit = 100
)

// OpEventView is one chronological lifecycle event returned in OpView.
type OpEventView struct {
	At     time.Time   `json:"at"`
	From   string      `json:"from"`
	To     string      `json:"to"`
	Actor  string      `json:"actor"`
	Detail EventDetail `json:"detail,omitempty"`
}

// OpView is the read model returned by Service.Get and the operations resource (STORY-05-08).
// It intentionally excludes raw intent_json and exposes preview_text instead.
type OpView struct {
	OpID           string          `json:"op_id"`
	Kind           string          `json:"kind"`
	Account        string          `json:"account"`
	Phase          domain.Phase    `json:"phase"`
	ConfirmChannel string          `json:"confirm_channel,omitempty"`
	PreviewText    string          `json:"preview_text"`
	ExpiresAt      *time.Time      `json:"expires_at,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
	MediaID        string          `json:"media_id,omitempty"`
	Permalink      string          `json:"permalink,omitempty"`
	Error          json.RawMessage `json:"error,omitempty"`
	Events         []OpEventView   `json:"events"`
}

// OpSummary is one item in ListPage returned by Service.List.
type OpSummary struct {
	OpID           string       `json:"op_id"`
	Kind           string       `json:"kind"`
	Account        string       `json:"account"`
	Phase          domain.Phase `json:"phase"`
	ConfirmChannel string       `json:"confirm_channel,omitempty"`
	PreviewText    string       `json:"preview_text"`
	ExpiresAt      *time.Time   `json:"expires_at,omitempty"`
	CreatedAt      time.Time    `json:"created_at"`
	UpdatedAt      time.Time    `json:"updated_at"`
	MediaID        string       `json:"media_id,omitempty"`
	Permalink      string       `json:"permalink,omitempty"`
}

// ListFilter configures Service.List filtering and keyset pagination.
type ListFilter struct {
	Phases  []domain.Phase
	Account string
	Since   time.Time
	Until   time.Time
	Limit   int
	Cursor  string
}

// ListPage is one page of operations ordered by created_at DESC, id DESC.
type ListPage struct {
	Items      []OpSummary `json:"items"`
	NextCursor string      `json:"next_cursor,omitempty"`
}

// Get returns the full OpView for opID if owned by principal, or errs.CodeNotFound otherwise.
// Foreign operations return the exact same not_found error as unknown IDs (principal isolation).
func (s *Service) Get(ctx context.Context, principal, opID string) (OpView, error) {
	if s == nil || s.db == nil {
		return OpView{}, errs.New(errs.CodeInternal, "ops service is not initialized")
	}
	if opID == "" {
		return OpView{}, errs.InvalidArgument("op_id", "operation id is required")
	}

	op, err := s.db.Operations().Get(ctx, opID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return OpView{}, errs.New(errs.CodeNotFound, fmt.Sprintf("operation %q not found", opID))
		}
		return OpView{}, fmt.Errorf("ops: get operation %s: %w", opID, err)
	}
	if op.PrincipalID != principal {
		return OpView{}, errs.New(errs.CodeNotFound, fmt.Sprintf("operation %q not found", opID))
	}

	events, err := s.loadEvents(ctx, op.ID)
	if err != nil {
		return OpView{}, fmt.Errorf("ops: get events for %s: %w", op.ID, err)
	}

	view := OpView{
		OpID:           op.ID,
		Kind:           op.Kind,
		Account:        op.AccountID,
		Phase:          op.Phase,
		ConfirmChannel: op.ConfirmChannel,
		PreviewText:    op.PreviewText,
		CreatedAt:      op.CreatedAt.UTC(),
		UpdatedAt:      op.UpdatedAt.UTC(),
		MediaID:        op.MediaID,
		Permalink:      op.Permalink,
		Events:         events,
	}
	if !op.ExpiresAt.IsZero() {
		exp := op.ExpiresAt.UTC()
		view.ExpiresAt = &exp
	}
	if op.ErrorJSON != "" {
		view.Error = json.RawMessage(op.ErrorJSON)
	}
	return view, nil
}

// List returns operations owned by principal matching filter, ordered by created_at DESC, id DESC.
func (s *Service) List(ctx context.Context, principal string, filter ListFilter) (ListPage, error) {
	if s == nil || s.db == nil {
		return ListPage{}, errs.New(errs.CodeInternal, "ops service is not initialized")
	}

	limit := filter.Limit
	if limit <= 0 {
		limit = DefaultListLimit
	}
	if limit > MaxListLimit {
		limit = MaxListLimit
	}

	clauses := []string{"principal_id = ?"}
	args := []any{principal}

	if len(filter.Phases) > 0 {
		placeholders := make([]string, len(filter.Phases))
		for i, p := range filter.Phases {
			placeholders[i] = "?"
			args = append(args, string(p))
		}
		clauses = append(clauses, "phase IN ("+strings.Join(placeholders, ",")+")")
	}
	if filter.Account != "" {
		clauses = append(clauses, "account_id = ?")
		args = append(args, filter.Account)
	}
	if !filter.Since.IsZero() {
		clauses = append(clauses, "created_at >= ?")
		args = append(args, filter.Since.UTC().Format(sortableTimeLayout))
	}
	if !filter.Until.IsZero() {
		clauses = append(clauses, "created_at <= ?")
		args = append(args, filter.Until.UTC().Format(sortableTimeLayout))
	}
	if filter.Cursor != "" {
		cAt, cID, ok := decodeCursor(filter.Cursor)
		if !ok {
			return ListPage{}, errs.InvalidArgument("cursor", "invalid pagination cursor")
		}
		clauses = append(clauses, "(created_at < ? OR (created_at = ? AND id < ?))")
		args = append(args, cAt, cAt, cID)
	}

	args = append(args, limit+1)
	//nolint:gosec // clauses contains only static SQL fragments with parameterized placeholders.
	q := `SELECT id, kind, account_id, phase, confirm_channel, preview_text, expires_at, created_at, updated_at, media_id, permalink
FROM operations
WHERE ` + strings.Join(clauses, " AND ") + `
ORDER BY created_at DESC, id DESC
LIMIT ?`

	rows, err := s.db.SQL().QueryContext(ctx, q, args...)
	if err != nil {
		return ListPage{}, fmt.Errorf("ops: list operations: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]OpSummary, 0)
	var rawCreatedAts []string
	for rows.Next() {
		var (
			item       OpSummary
			phase      string
			expiresAt  string
			createdAt  string
			updatedAt  string
		)
		if err := rows.Scan(
			&item.OpID, &item.Kind, &item.Account, &phase, &item.ConfirmChannel,
			&item.PreviewText, &expiresAt, &createdAt, &updatedAt, &item.MediaID, &item.Permalink,
		); err != nil {
			return ListPage{}, fmt.Errorf("ops: scan listed operation: %w", err)
		}
		item.Phase = domain.Phase(phase)
		if expiresAt != "" {
			t, parseErr := time.Parse(time.RFC3339Nano, expiresAt)
			if parseErr != nil {
				return ListPage{}, fmt.Errorf("ops: parse expires_at: %w", parseErr)
			}
			utc := t.UTC()
			item.ExpiresAt = &utc
		}
		if createdAt != "" {
			t, parseErr := time.Parse(time.RFC3339Nano, createdAt)
			if parseErr != nil {
				return ListPage{}, fmt.Errorf("ops: parse created_at: %w", parseErr)
			}
			item.CreatedAt = t.UTC()
		}
		if updatedAt != "" {
			t, parseErr := time.Parse(time.RFC3339Nano, updatedAt)
			if parseErr != nil {
				return ListPage{}, fmt.Errorf("ops: parse updated_at: %w", parseErr)
			}
			item.UpdatedAt = t.UTC()
		}
		items = append(items, item)
		rawCreatedAts = append(rawCreatedAts, createdAt)
	}
	if err := rows.Err(); err != nil {
		return ListPage{}, fmt.Errorf("ops: iterate listed operations: %w", err)
	}

	page := ListPage{Items: items}
	if len(items) > limit && len(rawCreatedAts) >= limit {
		page.Items = items[:limit]
		lastIdx := limit - 1
		page.NextCursor = encodeCursor(rawCreatedAts[lastIdx], page.Items[lastIdx].OpID)
	}
	return page, nil
}

func (s *Service) loadEvents(ctx context.Context, opID string) ([]OpEventView, error) {
	rows, err := s.db.SQL().QueryContext(ctx,
		`SELECT at, from_phase, to_phase, actor, detail_json FROM operation_events WHERE op_id = ? ORDER BY id ASC`,
		opID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	events := make([]OpEventView, 0)
	for rows.Next() {
		var (
			atRaw      string
			fromPhase  string
			toPhase    string
			actor      string
			detailJSON string
		)
		if err := rows.Scan(&atRaw, &fromPhase, &toPhase, &actor, &detailJSON); err != nil {
			return nil, err
		}
		at, err := time.Parse(time.RFC3339Nano, atRaw)
		if err != nil {
			return nil, fmt.Errorf("parse event at: %w", err)
		}
		var detail EventDetail
		if detailJSON != "" && detailJSON != "{}" {
			_ = json.Unmarshal([]byte(detailJSON), &detail)
		}
		events = append(events, OpEventView{
			At:     at.UTC(),
			From:   fromPhase,
			To:     toPhase,
			Actor:  actor,
			Detail: detail,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return events, nil
}

func encodeCursor(createdAtRaw, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(createdAtRaw + "|" + id))
}

func decodeCursor(cursor string) (createdAtRaw, id string, ok bool) {
	b, err := base64.RawURLEncoding.Strict().DecodeString(cursor)
	if err != nil {
		return "", "", false
	}
	at, opID, found := strings.Cut(string(b), "|")
	if !found || at == "" || opID == "" {
		return "", "", false
	}
	return at, opID, true
}
