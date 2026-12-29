package tools

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
)

const (
	// DefaultIGListStoriesLimit is the default page size for ig_list_stories.
	DefaultIGListStoriesLimit = instagram.DefaultStoriesLimit
	// MaxIGListStoriesLimit is the maximum page size for ig_list_stories.
	MaxIGListStoriesLimit = instagram.MaxStoriesLimit
)

// IGListStoriesArgs holds validated arguments for ig_list_stories.
// Cursor holds the decoded Meta `after` cursor (empty on page 1).
type IGListStoriesArgs struct {
	Account string
	Limit   int
	Cursor  string
	Format  string
}

// ParseIGListStoriesArgs validates raw JSON arguments for ig_list_stories:
//   - limit: 1..50, default 25
//   - cursor: optional opaque base64url cursor encoded by EncodeIGCursor
//   - format: "json" (default) or "compact"
func ParseIGListStoriesArgs(raw json.RawMessage, acct domain.AccountID) (IGListStoriesArgs, error) {
	var in struct {
		Account string `json:"account"`
		Limit   *int   `json:"limit"`
		Cursor  string `json:"cursor"`
		Format  string `json:"format"`
	}
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && string(trimmed) != "null" {
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			return IGListStoriesArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_list_stories arguments: %v", err))
		}
	}

	limit := DefaultIGListStoriesLimit
	if in.Limit != nil {
		if *in.Limit < 1 || *in.Limit > MaxIGListStoriesLimit {
			return IGListStoriesArgs{}, errs.InvalidArgument("limit", fmt.Sprintf("limit must be between 1 and %d", MaxIGListStoriesLimit))
		}
		limit = *in.Limit
	}

	after := ""
	if cur := strings.TrimSpace(in.Cursor); cur != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(cur)
		if err != nil {
			return IGListStoriesArgs{}, errs.InvalidArgument("cursor", "malformed cursor")
		}
		var payload igCursorPayload
		if err := json.Unmarshal(decoded, &payload); err != nil {
			return IGListStoriesArgs{}, errs.InvalidArgument("cursor", "malformed cursor")
		}
		if strings.TrimSpace(payload.AccountID) == "" || strings.TrimSpace(payload.After) == "" {
			return IGListStoriesArgs{}, errs.InvalidArgument("cursor", "malformed cursor")
		}
		if acct != "" && payload.AccountID != string(acct) {
			return IGListStoriesArgs{}, errs.InvalidArgument("cursor", "cursor belongs to a different account")
		}
		after = payload.After
	}

	format, err := parseStoriesFormat(in.Format)
	if err != nil {
		return IGListStoriesArgs{}, err
	}

	return IGListStoriesArgs{
		Account: strings.TrimSpace(in.Account),
		Limit:   limit,
		Cursor:  after,
		Format:  format,
	}, nil
}

// IGGetStoryInsightsArgs holds validated arguments for ig_get_story_insights.
type IGGetStoryInsightsArgs struct {
	Account string
	StoryID string
	Metrics []string
	Format  string
}

// ParseIGGetStoryInsightsArgs validates raw JSON arguments for ig_get_story_insights:
//   - story_id: required non-empty string
//   - metrics: optional list validated via instagram.ValidateStoryMetrics
//   - format: "json" (default) or "compact"
func ParseIGGetStoryInsightsArgs(raw json.RawMessage) (IGGetStoryInsightsArgs, error) {
	var in struct {
		Account string   `json:"account"`
		StoryID string   `json:"story_id"`
		Metrics []string `json:"metrics"`
		Format  string   `json:"format"`
	}
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && string(trimmed) != "null" {
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			return IGGetStoryInsightsArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_get_story_insights arguments: %v", err))
		}
	}

	storyID := strings.TrimSpace(in.StoryID)
	if storyID == "" {
		return IGGetStoryInsightsArgs{}, errs.InvalidArgument("story_id", "story_id is required")
	}

	metrics, err := instagram.ValidateStoryMetrics(in.Metrics)
	if err != nil {
		return IGGetStoryInsightsArgs{}, err
	}

	format, err := parseStoriesFormat(in.Format)
	if err != nil {
		return IGGetStoryInsightsArgs{}, err
	}

	return IGGetStoryInsightsArgs{
		Account: strings.TrimSpace(in.Account),
		StoryID: storyID,
		Metrics: metrics,
		Format:  format,
	}, nil
}

func parseStoriesFormat(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "json":
		return "json", nil
	case "compact":
		return "compact", nil
	default:
		return "", errs.InvalidArgument("format", fmt.Sprintf("unsupported format %q: use json or compact", raw))
	}
}
