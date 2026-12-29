package instagram

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

const (
	// DefaultStoriesLimit is the default page size for ListStories.
	DefaultStoriesLimit = 25
	// MaxStoriesLimit is the maximum page size for ListStories.
	MaxStoriesLimit = 50
)

// StoryFields is the default field list requested for GET /{v}/{ig-user-id}/stories.
// Note: Active Instagram Stories expire after 24 hours on Meta.
var StoryFields = []string{
	"id",
	"media_type",
	"media_product_type",
	"media_url",
	"thumbnail_url",
	"permalink",
	"timestamp",
	"caption",
	"shortcode",
}

// DefaultStoryMetrics is the default set of Story insight metrics requested when
// the caller omits metrics on GetStoryInsights.
var DefaultStoryMetrics = []string{
	"views",
	"reach",
	"replies",
	"shares",
	"navigation",
}

// AllowedStoryMetrics is the official Meta Graph API v22+ allowlist of Instagram Story
// insight metrics. Retired metrics (impressions, plays) are rejected with a migration hint.
var AllowedStoryMetrics = map[string]bool{
	"views":              true,
	"reach":              true,
	"replies":            true,
	"shares":             true,
	"taps_forward":       true,
	"taps_back":          true,
	"exits":              true,
	"navigation":         true,
	"follows":            true,
	"profile_visits":     true,
	"profile_activity":   true,
	"total_interactions": true,
}

// StoryItem represents one active (24-hour) Instagram Story returned by GET /{v}/{ig-user-id}/stories.
type StoryItem struct {
	ID               string    `json:"id"`
	MediaType        string    `json:"media_type"`
	MediaProductType string    `json:"media_product_type,omitempty"`
	MediaURL         string    `json:"media_url,omitempty"`
	ThumbnailURL     string    `json:"thumbnail_url,omitempty"`
	Permalink        string    `json:"permalink,omitempty"`
	Timestamp        time.Time `json:"timestamp,omitempty"`
	Caption          string    `json:"caption,omitempty"`
	Shortcode        string    `json:"shortcode,omitempty"`
}

// StoriesPage is a cursor-paginated page of active Instagram Stories.
// After is populated only when paging.next is present and never leaks Meta's paging.next URL.
type StoriesPage = Page[StoryItem]

// StoryInsightsResult is the decoded response of GET /{v}/{story-id}/insights.
type StoryInsightsResult struct {
	StoryID  string           `json:"story_id"`
	Scope    string           `json:"scope"`
	Values   []InsightMetric  `json:"values"`
	Warnings []InsightWarning `json:"warnings,omitempty"`
}

// StoriesClient exposes official Instagram Stories listing and Story Insights
// Graph API endpoints. Kept separate from Client so existing Client mocks remain
// backward-compatible.
type StoriesClient interface {
	ListStories(ctx context.Context, igUserID string, limit int, after string) (StoriesPage, error)
	GetStoryInsights(ctx context.Context, storyID string, metrics []string) (StoryInsightsResult, error)
}

var _ StoriesClient = (*HTTPClient)(nil)

type rawStoryItem struct {
	ID               string `json:"id"`
	MediaType        string `json:"media_type"`
	MediaProductType string `json:"media_product_type,omitempty"`
	MediaURL         string `json:"media_url,omitempty"`
	ThumbnailURL     string `json:"thumbnail_url,omitempty"`
	Permalink        string `json:"permalink,omitempty"`
	Timestamp        string `json:"timestamp,omitempty"`
	Caption          string `json:"caption,omitempty"`
	Shortcode        string `json:"shortcode,omitempty"`
}

type rawStoriesList struct {
	Data   []rawStoryItem `json:"data"`
	Paging *rawPaging     `json:"paging,omitempty"`
}

// DecodeStories decodes a raw GET /{v}/{ig-user-id}/stories JSON response into StoriesPage.
func DecodeStories(raw []byte) (StoriesPage, error) {
	var resp rawStoriesList
	if err := json.Unmarshal(raw, &resp); err != nil {
		return StoriesPage{}, fmt.Errorf("instagram: decode stories list: %w", err)
	}
	items := make([]StoryItem, 0, len(resp.Data))
	for _, r := range resp.Data {
		ts, err := parseMetaTimestamp(r.Timestamp)
		if err != nil {
			return StoriesPage{}, fmt.Errorf("instagram: decode story %q timestamp: %w", r.ID, err)
		}
		items = append(items, StoryItem{
			ID:               r.ID,
			MediaType:        r.MediaType,
			MediaProductType: r.MediaProductType,
			MediaURL:         r.MediaURL,
			ThumbnailURL:     r.ThumbnailURL,
			Permalink:        r.Permalink,
			Timestamp:        ts,
			Caption:          r.Caption,
			Shortcode:        r.Shortcode,
		})
	}
	after := ""
	if resp.Paging != nil && resp.Paging.Next != "" && resp.Paging.Cursors != nil {
		after = resp.Paging.Cursors.After
	}
	return StoriesPage{
		Items: items,
		After: after,
	}, nil
}

// ValidateStoryMetrics normalizes and validates Instagram Story insight metrics against
// AllowedStoryMetrics. Empty input returns a copy of DefaultStoryMetrics. Retired metrics
// (such as impressions or plays) are rejected with an actionable migration hint (use 'views').
func ValidateStoryMetrics(metrics []string) ([]string, error) {
	if len(metrics) == 0 {
		return slices.Clone(DefaultStoryMetrics), nil
	}
	seen := make(map[string]bool, len(metrics))
	out := make([]string, 0, len(metrics))
	for _, raw := range metrics {
		m := strings.ToLower(strings.TrimSpace(raw))
		if m == "" {
			return nil, errs.InvalidArgument("metrics", "metric name must not be empty")
		}
		if replacement, retired := RetiredMetrics[m]; retired {
			return nil, errs.New(
				errs.CodeInvalidArgument,
				fmt.Sprintf("story insight metric %q is retired; use '%s' instead", m, replacement),
				errs.WithDetails{"field": "metrics", "metric": m, "replacement": replacement},
				errs.WithHint(fmt.Sprintf("use '%s' instead of retired metric '%s'", replacement, m)),
			)
		}
		if !AllowedStoryMetrics[m] {
			return nil, errs.New(
				errs.CodeInvalidArgument,
				fmt.Sprintf("unsupported story insight metric %q", m),
				errs.WithDetails{"field": "metrics", "metric": m, "scope": "story"},
			)
		}
		if !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	return out, nil
}

// ListStories fetches one page of active (24-hour) Instagram Stories via
// GET /{v}/{ig-user-id}/stories routed through the client's profile host
// (graph.facebook.com for fb_login_page/unified, graph.instagram.com for ig_login).
func (c *HTTPClient) ListStories(ctx context.Context, igUserID string, limit int, after string) (StoriesPage, error) {
	if limit < 0 || limit > MaxStoriesLimit {
		return StoriesPage{}, errs.InvalidArgument("limit", fmt.Sprintf("limit must be between 1 and %d", MaxStoriesLimit))
	}
	seg := strings.TrimSpace(igUserID)
	if seg == "" {
		seg = c.userSegment()
	}

	q := url.Values{}
	q.Set("fields", strings.Join(StoryFields, ","))
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if cur := strings.TrimSpace(after); cur != "" {
		q.Set("after", cur)
	}

	var raw json.RawMessage
	if err := c.graph.Get(ctx, seg+"/stories", c.token, q, &raw); err != nil {
		return StoriesPage{}, mapIGPersonalError(err)
	}
	return DecodeStories(raw)
}

// GetStoryInsights fetches official Story insights metrics via GET /{v}/{story-id}/insights.
// Validates metrics against AllowedStoryMetrics before issuing any Meta API request.
func (c *HTTPClient) GetStoryInsights(ctx context.Context, storyID string, metrics []string) (StoryInsightsResult, error) {
	sid := strings.TrimSpace(storyID)
	if sid == "" {
		return StoryInsightsResult{}, errs.InvalidArgument("story_id", "story_id is required")
	}
	validated, err := ValidateStoryMetrics(metrics)
	if err != nil {
		return StoryInsightsResult{}, err
	}

	q := url.Values{}
	q.Set("metric", strings.Join(validated, ","))

	var raw json.RawMessage
	if err := c.graph.Get(ctx, sid+"/insights", c.token, q, &raw); err != nil {
		return StoryInsightsResult{}, mapIGScopeError(err, c.insightsScopeName())
	}
	decoded, err := DecodeInsights(raw, "story")
	if err != nil {
		return StoryInsightsResult{}, err
	}
	values := decoded.Values
	if values == nil {
		values = []InsightMetric{}
	}
	return StoryInsightsResult{
		StoryID:  sid,
		Scope:    "story",
		Values:   values,
		Warnings: decoded.Warnings,
	}, nil
}
