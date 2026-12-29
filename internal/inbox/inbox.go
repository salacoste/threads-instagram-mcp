// Package inbox provides principal-scoped read access to persisted webhook inbox items (EPIC-13, STORY-13-04).
package inbox

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// Kind identifies the category of an inbox item.
type Kind string

const (
	KindReply   Kind = "reply"
	KindMention Kind = "mention"
	KindPublish Kind = "publish"
	KindDelete  Kind = "delete"
	KindDM      Kind = "dm"
)

// ResourceURI is the static MCP resource URI for the inbox feed.
const ResourceURI = "threads-instagram-mcp://inbox"

const (
	// DefaultLimit is the default page size for List when Query.Limit is 0.
	DefaultLimit = 20
	// MaxLimit is the maximum allowed page size for List.
	MaxLimit = 100

	sortableTimeLayout = "2006-01-02T15:04:05.000000000Z"
)

// ValidKind reports whether k is one of the five defined inbox kinds.
func ValidKind(k Kind) bool {
	switch k {
	case KindReply, KindMention, KindPublish, KindDelete, KindDM:
		return true
	default:
		return false
	}
}

// Item is one persisted or live-fetched inbox entry returned to callers.
// Text and Username originate from untrusted remote payloads.
type Item struct {
	ID         string    `json:"id"`
	AccountID  string    `json:"account_id"`
	Platform   string    `json:"platform,omitempty"`
	Kind       Kind      `json:"kind"`
	RefID      string    `json:"ref_id"`
	At         time.Time `json:"at"`
	Text       string    `json:"text,omitempty"`
	Username   string    `json:"username,omitempty"`
	Handled    bool      `json:"handled,omitempty"`
	ViaWebhook bool      `json:"via_webhook,omitempty"`
	Unanswered *bool     `json:"unanswered,omitempty"`
}

// Query filters and paginates inbox items for a single principal.
type Query struct {
	PrincipalID    string
	AccountID      string
	Platform       string
	Kind           Kind
	Since          time.Time
	Limit          int
	Cursor         string
	IncludeHandled *bool
}

// Page is one newest-first page of inbox items.
type Page struct {
	Items      []Item `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
}

// TextPayload is the JSON structure stored in inbox_items.text_json.
type TextPayload struct {
	Text     string `json:"text,omitempty"`
	Username string `json:"username,omitempty"`
}

// EncodeTextJSON serializes untrusted text and username for storage in inbox_items.text_json.
func EncodeTextJSON(text, username string) (string, error) {
	if text == "" && username == "" {
		return "{}", nil
	}
	b, err := json.Marshal(TextPayload{Text: text, Username: username})
	if err != nil {
		return "", fmt.Errorf("inbox: marshal text_json: %w", err)
	}
	return string(b), nil
}

type cursorToken struct {
	At string `json:"at"`
	ID string `json:"id"`
}

// EncodeCursor encodes an inbox pagination cursor for (at, id).
func EncodeCursor(at time.Time, id string) (string, error) {
	return encodeCursor(at, id)
}

// DecodeCursor decodes and validates an inbox pagination cursor into (at, id).
func DecodeCursor(raw string) (time.Time, string, error) {
	tok, err := decodeCursor(raw)
	if err != nil {
		return time.Time{}, "", err
	}
	at, err := parseStoredTime(tok.At)
	if err != nil {
		return time.Time{}, "", errs.InvalidArgument("cursor", "invalid cursor timestamp")
	}
	return at, tok.ID, nil
}

func encodeCursor(at time.Time, id string) (string, error) {
	b, err := json.Marshal(cursorToken{
		At: at.UTC().Format(sortableTimeLayout),
		ID: id,
	})
	if err != nil {
		return "", fmt.Errorf("inbox: encode cursor: %w", err)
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
	if tok.At == "" || tok.ID == "" {
		return cursorToken{}, errs.InvalidArgument("cursor", "incomplete cursor")
	}
	if _, err := parseStoredTime(tok.At); err != nil {
		return cursorToken{}, errs.InvalidArgument("cursor", "invalid cursor timestamp")
	}
	return tok, nil
}

func parseStoredTime(s string) (time.Time, error) {
	if t, err := time.Parse(sortableTimeLayout, s); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC(), nil
	}
	return time.Time{}, fmt.Errorf("inbox: parse timestamp %q", s)
}

// List returns a newest-first page of inbox items strictly scoped to q.PrincipalID.
// Registered secrets are redacted from item text and username before returning.
func List(ctx context.Context, db *store.DB, q Query) (Page, error) {
	if db == nil {
		return Page{}, errs.New(errs.CodeInternal, "inbox database is not initialized")
	}
	principalID := strings.TrimSpace(q.PrincipalID)
	if principalID == "" {
		return Page{}, errs.InvalidArgument("principal_id", "principal_id is required")
	}

	limit := q.Limit
	if limit == 0 {
		limit = DefaultLimit
	}
	if limit < 0 || limit > MaxLimit {
		return Page{}, errs.InvalidArgument("limit", fmt.Sprintf("limit must be between 1 and %d", MaxLimit))
	}

	if q.Kind != "" && !ValidKind(q.Kind) {
		return Page{}, errs.InvalidArgument("kind", fmt.Sprintf("unsupported inbox kind %q", q.Kind))
	}

	platform := strings.ToLower(strings.TrimSpace(q.Platform))
	switch platform {
	case "", "all":
	case "threads", "instagram":
	default:
		return Page{}, errs.InvalidArgument("platform", fmt.Sprintf("unsupported platform %q", q.Platform))
	}

	var (
		where = []string{"a.principal_id = ?"}
		args  = []any{principalID}
	)

	if acct := strings.TrimSpace(q.AccountID); acct != "" {
		where = append(where, "i.account_id = ?")
		args = append(args, acct)
	}
	if platform == "threads" || platform == "instagram" {
		where = append(where, "a.platform = ?")
		args = append(args, platform)
	}
	if q.Kind != "" {
		where = append(where, "i.kind = ?")
		args = append(args, string(q.Kind))
	}
	if q.IncludeHandled != nil && !*q.IncludeHandled {
		where = append(where, "COALESCE(h.handled, 0) = 0")
	}
	if !q.Since.IsZero() {
		where = append(where, "i.at >= ?")
		args = append(args, q.Since.UTC().Format(sortableTimeLayout))
	}
	if q.Cursor != "" {
		tok, err := decodeCursor(q.Cursor)
		if err != nil {
			return Page{}, err
		}
		where = append(where, "(i.at < ? OR (i.at = ? AND i.id < ?))")
		args = append(args, tok.At, tok.At, tok.ID)
	}

	query := `
SELECT i.id, i.account_id, a.platform, i.kind, i.ref_id, i.at, i.text_json, COALESCE(h.handled, 0)
FROM inbox_items i
INNER JOIN accounts a ON a.id = i.account_id
LEFT JOIN inbox_handled h ON h.principal_id = a.principal_id AND h.item_id = i.id
WHERE ` + strings.Join(where, " AND ") + `
ORDER BY i.at DESC, i.id DESC
LIMIT ?`
	args = append(args, limit+1)

	rows, err := db.SQL().QueryContext(ctx, query, args...)
	if err != nil {
		return Page{}, fmt.Errorf("inbox: query items: %w", err)
	}
	defer func() { _ = rows.Close() }()

	reg := obs.DefaultRegistry()
	items := make([]Item, 0, limit)
	for rows.Next() {
		var (
			id           string
			acctID       string
			acctPlatform string
			kindStr      string
			refID        string
			atStr        string
			textJSON     string
			handledInt   int
		)
		if err := rows.Scan(&id, &acctID, &acctPlatform, &kindStr, &refID, &atStr, &textJSON, &handledInt); err != nil {
			return Page{}, fmt.Errorf("inbox: scan row: %w", err)
		}
		at, err := parseStoredTime(atStr)
		if err != nil {
			return Page{}, err
		}
		var tp TextPayload
		if strings.TrimSpace(textJSON) != "" {
			_ = json.Unmarshal([]byte(textJSON), &tp)
		}
		items = append(items, Item{
			ID:         id,
			AccountID:  acctID,
			Platform:   acctPlatform,
			Kind:       Kind(kindStr),
			RefID:      refID,
			At:         at,
			Text:       reg.RedactString(tp.Text),
			Username:   reg.RedactString(tp.Username),
			Handled:    handledInt != 0,
			ViaWebhook: true,
		})
	}
	if err := rows.Err(); err != nil {
		return Page{}, fmt.Errorf("inbox: iterate rows: %w", err)
	}

	var nextCursor string
	if len(items) > limit {
		items = items[:limit]
		last := items[len(items)-1]
		cur, err := encodeCursor(last.At, last.ID)
		if err != nil {
			return Page{}, err
		}
		nextCursor = cur
	}

	return Page{
		Items:      items,
		NextCursor: nextCursor,
	}, nil
}
