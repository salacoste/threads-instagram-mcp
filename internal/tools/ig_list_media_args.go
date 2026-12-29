package tools

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

const (
	// DefaultIGListMediaLimit is the default page size for ig_list_media.
	DefaultIGListMediaLimit = 25
	// MaxIGListMediaLimit is the maximum page size for ig_list_media.
	MaxIGListMediaLimit = 100
)

// IGListMediaArgs holds validated arguments for ig_list_media (STORY-16-04).
// Cursor holds the decoded Meta `after` token (empty on page 1).
type IGListMediaArgs struct {
	Account string
	Limit   int
	Cursor  string
	Format  string
}

type igCursorPayload struct {
	AccountID string `json:"account_id"`
	After     string `json:"after"`
}

// EncodeIGCursor encodes an opaque base64url cursor bound to acct and Meta's after token.
func EncodeIGCursor(acct domain.AccountID, after string) string {
	if strings.TrimSpace(after) == "" {
		return ""
	}
	b, err := json.Marshal(igCursorPayload{
		AccountID: string(acct),
		After:     after,
	})
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// ParseIGListMediaArgs validates raw JSON arguments for ig_list_media:
//   - limit: 1..100, default 25
//   - cursor: optional opaque base64url of {"account_id","after"}; malformed or
//     foreign-account cursors return invalid_argument with details.field="cursor".
func ParseIGListMediaArgs(raw json.RawMessage, acct domain.AccountID) (IGListMediaArgs, error) {
	var in struct {
		Account string `json:"account"`
		Limit   *int   `json:"limit"`
		Cursor  string `json:"cursor"`
		Format  string `json:"format"`
	}
	if len(bytes.TrimSpace(raw)) > 0 && string(bytes.TrimSpace(raw)) != "null" {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			return IGListMediaArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_list_media arguments: %v", err))
		}
	}

	limit := DefaultIGListMediaLimit
	if in.Limit != nil {
		if *in.Limit < 1 || *in.Limit > MaxIGListMediaLimit {
			return IGListMediaArgs{}, errs.InvalidArgument("limit", fmt.Sprintf("limit must be between 1 and %d", MaxIGListMediaLimit))
		}
		limit = *in.Limit
	}

	after := ""
	if cur := strings.TrimSpace(in.Cursor); cur != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(cur)
		if err != nil {
			return IGListMediaArgs{}, errs.InvalidArgument("cursor", "malformed cursor")
		}
		var payload igCursorPayload
		if err := json.Unmarshal(decoded, &payload); err != nil {
			return IGListMediaArgs{}, errs.InvalidArgument("cursor", "malformed cursor")
		}
		if strings.TrimSpace(payload.AccountID) == "" || strings.TrimSpace(payload.After) == "" {
			return IGListMediaArgs{}, errs.InvalidArgument("cursor", "malformed cursor")
		}
		if acct != "" && payload.AccountID != string(acct) {
			return IGListMediaArgs{}, errs.InvalidArgument("cursor", "cursor belongs to a different account")
		}
		after = payload.After
	}

	format := strings.ToLower(strings.TrimSpace(in.Format))
	switch format {
	case "", "json":
		format = "json"
	case "compact":
	default:
		return IGListMediaArgs{}, errs.InvalidArgument("format", fmt.Sprintf("unsupported format %q: use json or compact", in.Format))
	}

	return IGListMediaArgs{
		Account: strings.TrimSpace(in.Account),
		Limit:   limit,
		Cursor:  after,
		Format:  format,
	}, nil
}
