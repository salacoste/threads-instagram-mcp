package threads

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/graph"
)

// ThreadsAPI is the seam implemented by Client for all Threads Graph API operations
// needed by EPIC-03 and EPIC-04..08.
type ThreadsAPI interface {
	Me(ctx context.Context, token string) (Profile, error)
	ListPosts(ctx context.Context, token, userID string, opts ListPostsOptions) (PostPage, error)
	GetPost(ctx context.Context, token, postID string, fields []string) (Post, error)
	Replies(ctx context.Context, token, postID string, opts PageOptions) (ReplyPage, error)
	Conversation(ctx context.Context, token, postID string, opts PageOptions) (ReplyPage, error)
	Mentions(ctx context.Context, token, userID string, opts PageOptions) (PostPage, error)
	KeywordSearch(ctx context.Context, token string, opts SearchOptions) (PostPage, error)
	MediaInsights(ctx context.Context, token, postID string, metrics []string) ([]InsightMetric, error)
	UserInsights(ctx context.Context, token, userID string, opts UserInsightsOptions) ([]InsightMetric, error)
	CreateContainer(ctx context.Context, token, userID string, req CreateContainerRequest) (string, error)
	ContainerStatus(ctx context.Context, token, containerID string) (ContainerStatusResult, error)
	Publish(ctx context.Context, token, userID, creationID string) (string, error)
	Delete(ctx context.Context, token, postID string) (DeleteResult, error)
	PublishingLimit(ctx context.Context, token, userID string) (domain.LimitSnapshot, error)
	Repost(ctx context.Context, token, postID string) (string, error)
	HideReply(ctx context.Context, token, replyID string) error
	UnhideReply(ctx context.Context, token, replyID string) error
	PendingReplies(ctx context.Context, token, postID string, opts PageOptions) (PendingReplyPage, error)
	ManagePendingReply(ctx context.Context, token, replyID string, approve bool) error
	DebugToken(ctx context.Context, token, inputToken string) (TokenDebug, error)
	ExchangeCode(ctx context.Context, req ExchangeCodeRequest) (ShortLivedToken, error)
	ExchangeLongLived(ctx context.Context, shortToken, clientSecret string) (LongLivedToken, error)
	RefreshToken(ctx context.Context, token string) (LongLivedToken, error)
	ProfileLookup(ctx context.Context, token, username string) (PublicProfile, error)
	ProfilePosts(ctx context.Context, token, username string, limit int, after string) (PostPage, error)
	SearchLocations(ctx context.Context, token, query string, lat, lng *float64) ([]Location, error)
	GetLocation(ctx context.Context, token, locationID string) (Location, error)
}

// Client implements ThreadsAPI on top of *graph.Client.
type Client struct {
	Graph *graph.Client
}

var _ ThreadsAPI = (*Client)(nil)

// New creates a Threads API client backed by g.
func New(g *graph.Client) *Client {
	return &Client{Graph: g}
}

func userSegment(userID string) string {
	if strings.TrimSpace(userID) == "" {
		return "me"
	}
	return strings.TrimSpace(userID)
}

// Me fetches the authenticated account's Threads profile (STORY-04-02).
func (c *Client) Me(ctx context.Context, token string) (Profile, error) {
	q := url.Values{}
	q.Set("fields", strings.Join(ProfileFields, ","))
	var out Profile
	if err := c.Graph.Get(ctx, "me", token, q, &out); err != nil {
		return Profile{}, err
	}
	return out, nil
}

// ListPosts lists the account's published Threads posts with cursor and time filtering (STORY-04-03).
func (c *Client) ListPosts(ctx context.Context, token, userID string, opts ListPostsOptions) (PostPage, error) {
	q := url.Values{}
	fields := opts.Fields
	if len(fields) == 0 {
		fields = DefaultPostFields
	}
	q.Set("fields", strings.Join(fields, ","))
	if opts.Limit > 0 {
		q.Set("limit", strconv.Itoa(opts.Limit))
	}
	if opts.Cursor != "" {
		q.Set("after", opts.Cursor)
	}
	if !opts.Since.IsZero() {
		q.Set("since", strconv.FormatInt(opts.Since.Unix(), 10))
	}
	if !opts.Until.IsZero() {
		q.Set("until", strconv.FormatInt(opts.Until.Unix(), 10))
	}

	var resp struct {
		Data   []Post  `json:"data"`
		Paging *paging `json:"paging,omitempty"`
	}
	if err := c.Graph.Get(ctx, userSegment(userID)+"/threads", token, q, &resp); err != nil {
		return PostPage{}, err
	}
	if resp.Data == nil {
		resp.Data = []Post{}
	}
	return PostPage{Posts: resp.Data, NextCursor: resp.Paging.nextCursor()}, nil
}

// GetPost fetches a single Threads post by ID with the requested fields (STORY-04-03).
func (c *Client) GetPost(ctx context.Context, token, postID string, fields []string) (Post, error) {
	q := url.Values{}
	if len(fields) == 0 {
		fields = DefaultPostFields
	}
	q.Set("fields", strings.Join(fields, ","))
	var out Post
	if err := c.Graph.Get(ctx, strings.TrimSpace(postID), token, q, &out); err != nil {
		return Post{}, err
	}
	return out, nil
}

// Replies fetches direct replies to a post (STORY-04-04).
func (c *Client) Replies(ctx context.Context, token, postID string, opts PageOptions) (ReplyPage, error) {
	return c.replyList(ctx, token, strings.TrimSpace(postID)+"/replies", opts)
}

// Conversation fetches the full nested conversation under a post (STORY-04-04).
func (c *Client) Conversation(ctx context.Context, token, postID string, opts PageOptions) (ReplyPage, error) {
	return c.replyList(ctx, token, strings.TrimSpace(postID)+"/conversation", opts)
}

func (c *Client) replyList(ctx context.Context, token, endpoint string, opts PageOptions) (ReplyPage, error) {
	q := url.Values{}
	fields := opts.Fields
	if len(fields) == 0 {
		fields = DefaultReplyFields
	}
	q.Set("fields", strings.Join(fields, ","))
	if opts.Limit > 0 {
		q.Set("limit", strconv.Itoa(opts.Limit))
	}
	if opts.Cursor != "" {
		q.Set("after", opts.Cursor)
	}
	var resp struct {
		Data   []Reply `json:"data"`
		Paging *paging `json:"paging,omitempty"`
	}
	if err := c.Graph.Get(ctx, endpoint, token, q, &resp); err != nil {
		return ReplyPage{}, err
	}
	if resp.Data == nil {
		resp.Data = []Reply{}
	}
	return ReplyPage{Replies: resp.Data, NextCursor: resp.Paging.nextCursor()}, nil
}

// Mentions lists posts that mention the account (STORY-04-04).
func (c *Client) Mentions(ctx context.Context, token, userID string, opts PageOptions) (PostPage, error) {
	q := url.Values{}
	fields := opts.Fields
	if len(fields) == 0 {
		fields = DefaultPostFields
	}
	q.Set("fields", strings.Join(fields, ","))
	if opts.Limit > 0 {
		q.Set("limit", strconv.Itoa(opts.Limit))
	}
	if opts.Cursor != "" {
		q.Set("after", opts.Cursor)
	}
	var resp struct {
		Data   []Post  `json:"data"`
		Paging *paging `json:"paging,omitempty"`
	}
	if err := c.Graph.Get(ctx, userSegment(userID)+"/mentions", token, q, &resp); err != nil {
		return PostPage{}, err
	}
	if resp.Data == nil {
		resp.Data = []Post{}
	}
	return PostPage{Posts: resp.Data, NextCursor: resp.Paging.nextCursor()}, nil
}

// KeywordSearch searches Threads posts by keyword or tag (STORY-04-05).
func (c *Client) KeywordSearch(ctx context.Context, token string, opts SearchOptions) (PostPage, error) {
	q := url.Values{}
	q.Set("q", opts.Query)
	if opts.SearchType != "" {
		q.Set("search_type", opts.SearchType)
	}
	if opts.SearchMode != "" {
		q.Set("search_mode", opts.SearchMode)
	}
	if opts.MediaType != "" {
		q.Set("media_type", opts.MediaType)
	}
	if !opts.Since.IsZero() {
		q.Set("since", strconv.FormatInt(opts.Since.Unix(), 10))
	}
	if !opts.Until.IsZero() {
		q.Set("until", strconv.FormatInt(opts.Until.Unix(), 10))
	}
	if opts.AuthorUsername != "" {
		q.Set("author_username", opts.AuthorUsername)
	}
	if opts.Limit > 0 {
		q.Set("limit", strconv.Itoa(opts.Limit))
	}
	if opts.Cursor != "" {
		q.Set("after", opts.Cursor)
	}
	fields := opts.Fields
	if len(fields) == 0 {
		fields = DefaultSearchFields
	}
	q.Set("fields", strings.Join(fields, ","))

	var resp struct {
		Data   []Post  `json:"data"`
		Paging *paging `json:"paging,omitempty"`
	}
	if err := c.Graph.Get(ctx, "keyword_search", token, q, &resp); err != nil {
		return PostPage{}, err
	}
	if resp.Data == nil {
		resp.Data = []Post{}
	}
	return PostPage{Posts: resp.Data, NextCursor: resp.Paging.nextCursor()}, nil
}

// MediaInsights fetches post-level insight metrics (STORY-04-06).
func (c *Client) MediaInsights(ctx context.Context, token, postID string, metrics []string) ([]InsightMetric, error) {
	q := url.Values{}
	if len(metrics) > 0 {
		q.Set("metric", strings.Join(metrics, ","))
	}
	var resp struct {
		Data []InsightMetric `json:"data"`
	}
	if err := c.Graph.Get(ctx, strings.TrimSpace(postID)+"/insights", token, q, &resp); err != nil {
		return nil, err
	}
	if resp.Data == nil {
		resp.Data = []InsightMetric{}
	}
	return resp.Data, nil
}

// UserInsights fetches profile-level insight metrics (STORY-04-06).
func (c *Client) UserInsights(ctx context.Context, token, userID string, opts UserInsightsOptions) ([]InsightMetric, error) {
	q := url.Values{}
	if len(opts.Metrics) > 0 {
		q.Set("metric", strings.Join(opts.Metrics, ","))
	}
	if opts.Breakdown != "" {
		q.Set("breakdown", opts.Breakdown)
	}
	if !opts.Since.IsZero() {
		q.Set("since", strconv.FormatInt(opts.Since.Unix(), 10))
	}
	if !opts.Until.IsZero() {
		q.Set("until", strconv.FormatInt(opts.Until.Unix(), 10))
	}
	var resp struct {
		Data []InsightMetric `json:"data"`
	}
	if err := c.Graph.Get(ctx, userSegment(userID)+"/threads_insights", token, q, &resp); err != nil {
		return nil, err
	}
	if resp.Data == nil {
		resp.Data = []InsightMetric{}
	}
	return resp.Data, nil
}

// CreateContainer creates a Threads media container (never retried by graph.Client).
func (c *Client) CreateContainer(ctx context.Context, token, userID string, req CreateContainerRequest) (string, error) {
	form := url.Values{}
	if req.MediaType != "" {
		form.Set("media_type", req.MediaType)
	}
	if req.Text != "" {
		form.Set("text", req.Text)
	}
	if req.ImageURL != "" {
		form.Set("image_url", req.ImageURL)
	}
	if req.VideoURL != "" {
		form.Set("video_url", req.VideoURL)
	}
	if len(req.Children) > 0 {
		form.Set("children", strings.Join(req.Children, ","))
	}
	if req.IsCarouselItem {
		form.Set("is_carousel_item", "true")
	}
	if req.ReplyToID != "" {
		form.Set("reply_to_id", req.ReplyToID)
	}
	if req.QuotePostID != "" {
		form.Set("quote_post_id", req.QuotePostID)
	}
	if req.TopicTag != "" {
		form.Set("topic_tag", req.TopicTag)
	}
	if req.ReplyControl != "" {
		rc, err := ValidateReplyControl(req.ReplyControl)
		if err != nil {
			return "", err
		}
		form.Set("reply_control", rc)
	}
	if req.AltText != "" {
		form.Set("alt_text", req.AltText)
	}
	if req.LinkAttachment != "" {
		form.Set("link_attachment", req.LinkAttachment)
	}
	if req.PollAttachment != nil {
		if strings.ToUpper(strings.TrimSpace(req.MediaType)) != "TEXT" {
			return "", errs.InvalidArgument("poll_attachment", "poll_attachment requires media_type=TEXT")
		}
		if req.GIFAttachment != nil || req.GIF != nil {
			return "", errs.InvalidArgument("poll_attachment", "poll_attachment cannot be combined with gif_attachment")
		}
		if strings.TrimSpace(req.ImageURL) != "" || strings.TrimSpace(req.VideoURL) != "" || len(req.Children) > 0 {
			return "", errs.InvalidArgument("poll_attachment", "poll_attachment cannot be combined with image, video, or carousel media")
		}
		encoded, err := req.PollAttachment.MarshalMetaJSON()
		if err != nil {
			return "", err
		}
		form.Set("poll_attachment", encoded)
	}
	if req.GIFAttachment != nil {
		if strings.ToUpper(strings.TrimSpace(req.MediaType)) != "TEXT" {
			return "", errs.InvalidArgument("gif_attachment", "gif_attachment requires media_type=TEXT")
		}
		if req.PollAttachment != nil || req.Poll != nil {
			return "", errs.InvalidArgument("gif_attachment", "gif_attachment cannot be combined with poll_attachment")
		}
		if strings.TrimSpace(req.ImageURL) != "" || strings.TrimSpace(req.VideoURL) != "" || len(req.Children) > 0 {
			return "", errs.InvalidArgument("gif_attachment", "gif_attachment cannot be combined with image, video, or carousel media")
		}
		encoded, err := req.GIFAttachment.MarshalMetaJSON()
		if err != nil {
			return "", err
		}
		form.Set("gif_attachment", encoded)
	}
	if req.Poll != nil && req.PollAttachment == nil {
		pollObj := make(map[string]any, len(req.Poll.Options)+1)
		optionKeys := []string{"option_a", "option_b", "option_c", "option_d"}
		for i, opt := range req.Poll.Options {
			if i < len(optionKeys) {
				pollObj[optionKeys[i]] = opt
			}
		}
		if req.Poll.DurationSeconds > 0 {
			pollObj["duration_seconds"] = req.Poll.DurationSeconds
		}
		b, err := json.Marshal(pollObj)
		if err != nil {
			return "", fmt.Errorf("encode poll_attachment: %w", err)
		}
		form.Set("poll_attachment", string(b))
	}
	if req.GIF != nil && req.GIFAttachment == nil {
		gifObj := map[string]string{
			"gif_id":   req.GIF.ID,
			"provider": req.GIF.Provider,
		}
		b, err := json.Marshal(gifObj)
		if err != nil {
			return "", fmt.Errorf("encode gif_attachment: %w", err)
		}
		form.Set("gif_attachment", string(b))
	}
	if req.Ghost {
		form.Set("is_ghost_post", "true")
	}
	if req.SpoilerMedia {
		form.Set("is_spoiler_media", "true")
	}
	if len(req.TextSpoilers) > 0 {
		type textEntity struct {
			EntityType string `json:"entity_type"`
			Offset     int    `json:"offset"`
			Length     int    `json:"length"`
		}
		entities := make([]textEntity, 0, len(req.TextSpoilers))
		for _, sp := range req.TextSpoilers {
			entities = append(entities, textEntity{
				EntityType: "spoiler",
				Offset:     sp.Offset,
				Length:     sp.Length,
			})
		}
		b, err := json.Marshal(entities)
		if err != nil {
			return "", fmt.Errorf("encode text_entities: %w", err)
		}
		form.Set("text_entities", string(b))
	}
	if req.TextAttachment != nil {
		b, err := json.Marshal(req.TextAttachment)
		if err != nil {
			return "", fmt.Errorf("encode text_attachment: %w", err)
		}
		form.Set("text_attachment", string(b))
	}
	if req.IsMadeWithAI && !req.IsCarouselItem {
		form.Set("is_ai_generated", "true")
	}
	if req.LocationID != "" {
		form.Set("location_id", req.LocationID)
	}
	if req.EnableReplyApprovals {
		form.Set("enable_reply_approvals", "true")
	}
	if req.CrossreshareToIG && !req.IsCarouselItem {
		form.Set("crossreshare_to_ig", "true")
		if req.CrossreshareToIGDarkMode {
			form.Set("crossreshare_to_ig_dark_mode", "true")
		}
	}
	if len(req.AllowlistedCountryCodes) > 0 && !req.IsCarouselItem {
		b, err := json.Marshal(req.AllowlistedCountryCodes)
		if err != nil {
			return "", fmt.Errorf("encode allowlisted_country_codes: %w", err)
		}
		form.Set("allowlisted_country_codes", string(b))
	}
	var resp struct {
		ID string `json:"id"`
	}
	if err := c.Graph.Post(ctx, userSegment(userID)+"/threads", token, nil, form, &resp); err != nil {
		return "", err
	}
	return resp.ID, nil
}

// ContainerStatus polls a media container's processing status (retried as a safe GET).
func (c *Client) ContainerStatus(ctx context.Context, token, containerID string) (ContainerStatusResult, error) {
	q := url.Values{}
	q.Set("fields", "id,status,error_message")
	var out ContainerStatusResult
	if err := c.Graph.Get(ctx, strings.TrimSpace(containerID), token, q, &out); err != nil {
		return ContainerStatusResult{}, err
	}
	return out, nil
}

// Publish publishes a finished media container (never retried by graph.Client).
func (c *Client) Publish(ctx context.Context, token, userID, creationID string) (string, error) {
	form := url.Values{}
	form.Set("creation_id", creationID)
	var resp struct {
		ID string `json:"id"`
	}
	if err := c.Graph.Post(ctx, userSegment(userID)+"/threads_publish", token, nil, form, &resp); err != nil {
		return "", err
	}
	return resp.ID, nil
}

// Delete deletes a published post by ID (never retried by graph.Client).
func (c *Client) Delete(ctx context.Context, token, postID string) (DeleteResult, error) {
	var out DeleteResult
	if err := c.Graph.Delete(ctx, strings.TrimSpace(postID), token, nil, &out); err != nil {
		return DeleteResult{}, err
	}
	return out, nil
}

// PublishingLimit fetches Meta's rolling 24 h publishing quota snapshot (STORY-08-02).
func (c *Client) PublishingLimit(ctx context.Context, token, userID string) (domain.LimitSnapshot, error) {
	q := url.Values{}
	q.Set("fields", "quota_usage,config,reply_quota_usage,reply_config,delete_quota_usage,delete_config")
	var resp struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := c.Graph.Get(ctx, userSegment(userID)+"/threads_publishing_limit", token, q, &resp); err != nil {
		return domain.LimitSnapshot{}, err
	}
	if len(resp.Data) == 0 {
		return domain.LimitSnapshot{}, nil
	}
	type limitConfig struct {
		QuotaTotal int `json:"quota_total"`
	}
	var row struct {
		QuotaUsage       int          `json:"quota_usage"`
		Config           *limitConfig `json:"config,omitempty"`
		ReplyQuotaUsage  int          `json:"reply_quota_usage"`
		ReplyConfig      *limitConfig `json:"reply_config,omitempty"`
		DeleteQuotaUsage int          `json:"delete_quota_usage"`
		DeleteConfig     *limitConfig `json:"delete_config,omitempty"`
	}
	if err := json.Unmarshal(resp.Data[0], &row); err != nil {
		return domain.LimitSnapshot{}, fmt.Errorf("decode publishing limit row: %w", err)
	}
	snap := domain.LimitSnapshot{
		QuotaUsage:       row.QuotaUsage,
		ReplyQuotaUsage:  row.ReplyQuotaUsage,
		DeleteQuotaUsage: row.DeleteQuotaUsage,
		ConfigJSON:       string(resp.Data[0]),
	}
	if row.Config != nil {
		snap.QuotaTotal = row.Config.QuotaTotal
	}
	if row.ReplyConfig != nil {
		snap.ReplyQuotaTotal = row.ReplyConfig.QuotaTotal
	}
	if row.DeleteConfig != nil {
		snap.DeleteQuotaTotal = row.DeleteConfig.QuotaTotal
	}
	return snap, nil
}

// Repost reposts an existing Threads post (never retried by graph.Client, STORY-07-06).
func (c *Client) Repost(ctx context.Context, token, postID string) (string, error) {
	var resp struct {
		ID string `json:"id"`
	}
	if err := c.Graph.Post(ctx, strings.TrimSpace(postID)+"/repost", token, nil, nil, &resp); err != nil {
		return "", err
	}
	return resp.ID, nil
}

// HideReply hides a reply under the authenticated user's post (STORY-10-01).
func (c *Client) HideReply(ctx context.Context, token, replyID string) error {
	return c.manageReply(ctx, token, replyID, true)
}

// UnhideReply unhides a previously hidden reply (STORY-10-01).
func (c *Client) UnhideReply(ctx context.Context, token, replyID string) error {
	return c.manageReply(ctx, token, replyID, false)
}

func (c *Client) manageReply(ctx context.Context, token, replyID string, hide bool) error {
	form := url.Values{}
	form.Set("hide", strconv.FormatBool(hide))
	var resp struct {
		Success bool `json:"success"`
	}
	return c.Graph.Post(ctx, strings.TrimSpace(replyID)+"/manage_reply", token, nil, form, &resp)
}

// PendingReplies lists pending or ignored replies awaiting approval on a post (STORY-10-03).
func (c *Client) PendingReplies(ctx context.Context, token, postID string, opts PageOptions) (PendingReplyPage, error) {
	q := url.Values{}
	fields := opts.Fields
	if len(fields) == 0 {
		fields = DefaultPendingReplyFields
	}
	q.Set("fields", strings.Join(fields, ","))
	if opts.Limit > 0 {
		q.Set("limit", strconv.Itoa(opts.Limit))
	}
	if opts.Cursor != "" {
		q.Set("after", opts.Cursor)
	}
	if opts.Status != "" {
		q.Set("approval_status", opts.Status)
	}
	var resp struct {
		Data   []PendingReply `json:"data"`
		Paging *paging        `json:"paging,omitempty"`
	}
	if err := c.Graph.Get(ctx, strings.TrimSpace(postID)+"/pending_replies", token, q, &resp); err != nil {
		return PendingReplyPage{}, err
	}
	if resp.Data == nil {
		resp.Data = []PendingReply{}
	}
	return PendingReplyPage{Replies: resp.Data, NextCursor: resp.Paging.nextCursor()}, nil
}

// ManagePendingReply approves or ignores a pending reply (STORY-10-03).
func (c *Client) ManagePendingReply(ctx context.Context, token, replyID string, approve bool) error {
	form := url.Values{}
	form.Set("approve", strconv.FormatBool(approve))
	var resp struct {
		Success bool `json:"success"`
	}
	return c.Graph.Post(ctx, strings.TrimSpace(replyID)+"/manage_pending_reply", token, nil, form, &resp)
}

// DebugToken inspects a token via GET /debug_token.
func (c *Client) DebugToken(ctx context.Context, token, inputToken string) (TokenDebug, error) {
	q := url.Values{}
	if inputToken != "" {
		q.Set("input_token", inputToken)
	}
	var resp struct {
		Data TokenDebug `json:"data"`
	}
	if err := c.Graph.Get(ctx, "debug_token", token, q, &resp); err != nil {
		return TokenDebug{}, err
	}
	return resp.Data, nil
}

// ExchangeCode exchanges an OAuth authorization code for a short-lived token via POST /oauth/access_token.
func (c *Client) ExchangeCode(ctx context.Context, req ExchangeCodeRequest) (ShortLivedToken, error) {
	grantType := req.GrantType
	if grantType == "" {
		grantType = "authorization_code"
	}
	form := url.Values{}
	form.Set("client_id", req.ClientID)
	form.Set("client_secret", req.ClientSecret)
	form.Set("grant_type", grantType)
	form.Set("redirect_uri", req.RedirectURI)
	form.Set("code", req.Code)
	var out ShortLivedToken
	if err := c.Graph.Post(ctx, "oauth/access_token", "", nil, form, &out); err != nil {
		return ShortLivedToken{}, err
	}
	return out, nil
}

// ExchangeLongLived exchanges a short-lived token for a 60-day long-lived token.
func (c *Client) ExchangeLongLived(ctx context.Context, shortToken, clientSecret string) (LongLivedToken, error) {
	q := url.Values{}
	q.Set("grant_type", "th_exchange_token")
	if clientSecret != "" {
		q.Set("client_secret", clientSecret)
	}
	var out LongLivedToken
	if err := c.Graph.Get(ctx, "access_token", shortToken, q, &out); err != nil {
		return LongLivedToken{}, err
	}
	return out, nil
}

// RefreshToken refreshes a long-lived Threads access token.
func (c *Client) RefreshToken(ctx context.Context, token string) (LongLivedToken, error) {
	q := url.Values{}
	q.Set("grant_type", "th_refresh_token")
	var out LongLivedToken
	if err := c.Graph.Get(ctx, "refresh_access_token", token, q, &out); err != nil {
		return LongLivedToken{}, err
	}
	return out, nil
}

const profileDiscoveryHint = "Looking up public Threads profiles requires the threads_profile_discovery permission (Standard Access is limited to Meta test accounts; request Advanced Access in Meta App Review for public profiles with >=100 followers)."

// ProfileLookup fetches a public Threads profile by username via GET /profile_lookup (FR-210).
func (c *Client) ProfileLookup(ctx context.Context, token, username string) (PublicProfile, error) {
	u := strings.TrimPrefix(strings.TrimSpace(username), "@")
	q := url.Values{}
	q.Set("username", u)
	q.Set("fields", strings.Join(PublicProfileFields, ","))
	var out PublicProfile
	if err := c.Graph.Get(ctx, "profile_lookup", token, q, &out); err != nil {
		return PublicProfile{}, enrichProfileDiscoveryError(err)
	}
	return out, nil
}

// ProfilePosts lists public posts for a Threads username via GET /profile_posts (FR-210).
func (c *Client) ProfilePosts(ctx context.Context, token, username string, limit int, after string) (PostPage, error) {
	u := strings.TrimPrefix(strings.TrimSpace(username), "@")
	q := url.Values{}
	q.Set("username", u)
	q.Set("fields", strings.Join(DefaultPostFields, ","))
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if after != "" {
		q.Set("after", after)
	}
	var resp struct {
		Data   []Post  `json:"data"`
		Paging *paging `json:"paging,omitempty"`
	}
	if err := c.Graph.Get(ctx, "profile_posts", token, q, &resp); err != nil {
		return PostPage{}, enrichProfileDiscoveryError(err)
	}
	if resp.Data == nil {
		resp.Data = []Post{}
	}
	return PostPage{Posts: resp.Data, NextCursor: resp.Paging.nextCursor()}, nil
}

func enrichProfileDiscoveryError(err error) error {
	e, ok := errs.As(err)
	if !ok {
		return err
	}
	switch e.Code {
	case errs.CodeMissingScope, errs.CodeAccountIneligible, errs.CodeNotFound, errs.CodeInvalidArgument, errs.CodeUpstreamError:
		if strings.Contains(e.Hint, "threads_profile_discovery") {
			return err
		}
		cp := *e
		if cp.Hint != "" {
			cp.Hint = cp.Hint + " " + profileDiscoveryHint
		} else {
			cp.Hint = profileDiscoveryHint
		}
		return &cp
	case errs.CodeConflict, errs.CodeInternal, errs.CodeUnavailable, errs.CodeToolDisabled,
		errs.CodeAccountRequired, errs.CodeConfirmationCodeInvalid, errs.CodeConfirmationDenied,
		errs.CodeConfirmationMismatch, errs.CodeKEKUnavailable, errs.CodeRateLimited,
		errs.CodeReauthRequired, errs.CodeCircuitOpen, errs.CodeMediaInvalid,
		errs.CodeMediaUnreachable, errs.CodeQuotaExceeded, errs.CodeURLBlocked,
		errs.CodeApprovalExpired, errs.CodeApprovalUsed, errs.CodePolicyViolation,
		errs.CodeUnsupportedProfile:
		return err
	default:
		return err
	}
}

// SearchLocations searches Threads locations via GET /location_search (FR-211).
// It sends q= first and automatically falls back to query= if Meta rejects q= with a parameter error.
func (c *Client) SearchLocations(ctx context.Context, token, query string, lat, lng *float64) ([]Location, error) {
	trimmed := strings.TrimSpace(query)
	base := url.Values{}
	base.Set("fields", strings.Join(DefaultLocationFields, ","))
	if lat != nil {
		base.Set("latitude", strconv.FormatFloat(*lat, 'f', -1, 64))
	}
	if lng != nil {
		base.Set("longitude", strconv.FormatFloat(*lng, 'f', -1, 64))
	}

	q := make(url.Values, len(base)+1)
	for k, v := range base {
		q[k] = v
	}
	if trimmed != "" {
		q.Set("q", trimmed)
	}

	var resp struct {
		Data []Location `json:"data"`
	}
	err := c.Graph.Get(ctx, "location_search", token, q, &resp)
	if err != nil && trimmed != "" && isLocationParamError(err) {
		fallback := make(url.Values, len(base)+1)
		for k, v := range base {
			fallback[k] = v
		}
		fallback.Set("query", trimmed)
		resp.Data = nil
		err = c.Graph.Get(ctx, "location_search", token, fallback, &resp)
	}
	if err != nil {
		return nil, err
	}
	if resp.Data == nil {
		resp.Data = []Location{}
	}
	return resp.Data, nil
}

func isLocationParamError(err error) bool {
	e, ok := errs.As(err)
	if !ok {
		return false
	}
	if e.Code == errs.CodeInvalidArgument {
		return true
	}
	return e.Upstream != nil && e.Upstream.Code == 100
}

// GetLocation fetches a single Threads location by ID via GET /{location_id} (FR-211).
func (c *Client) GetLocation(ctx context.Context, token, locationID string) (Location, error) {
	q := url.Values{}
	q.Set("fields", strings.Join(DefaultLocationFields, ","))
	var out Location
	if err := c.Graph.Get(ctx, strings.TrimSpace(locationID), token, q, &out); err != nil {
		return Location{}, err
	}
	return out, nil
}
