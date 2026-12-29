package instagram

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/graph"
)

// Client is the Instagram Graph API client bound to a specific auth profile,
// host, and token (STORY-16-03, STORY-16-04).
type Client interface {
	Me(ctx context.Context) (Me, error)
	MeByID(ctx context.Context, igUserID string) (Me, error)
	AssignedAccounts(ctx context.Context) ([]AccountRef, error)
	PageAccounts(ctx context.Context) ([]AccountRef, error)
	ListMedia(ctx context.Context, limit int, after string) (Page[Media], error)
	DebugToken(ctx context.Context, inputToken string) (TokenDebug, error)
	ExchangeCode(ctx context.Context, req ExchangeCodeRequest) (LongLivedToken, error)
	ExchangeLongLived(ctx context.Context, shortToken, clientSecret string) (LongLivedToken, error)
	RefreshToken(ctx context.Context) (LongLivedToken, error)
	PublishingLimit(ctx context.Context) (PublishingLimit, error)
	ListComments(ctx context.Context, mediaID string, limit int, after string) (CommentsPage, error)
	GetComment(ctx context.Context, commentID string) (Comment, error)
	ListReplies(ctx context.Context, commentID string) ([]Comment, error)
	ReplyComment(ctx context.Context, commentID, text string) (string, error)
	HideComment(ctx context.Context, commentID string, hide bool) error
	DeleteComment(ctx context.Context, commentID string) error
	GetInsights(ctx context.Context, igUserID string, req InsightsRequest) (Insights, error)
	ListConversations(ctx context.Context, igUserID string, limit int, after string) (ConversationsPage, error)
	GetConversation(ctx context.Context, threadID string, limit int) (Conversation, error)
	SendMessage(ctx context.Context, igUserID, recipient, text, tag string) (string, error)
}

// Publisher is the Instagram media container creation and publishing port
// (STORY-16-06, STORY-16-07). Only internal/publish may call CreateContainer
// and Publish (enforced by TestImportGraph_IGPublishOnlyFromExecutor).
type Publisher interface {
	CreateContainer(ctx context.Context, s ContainerSpec) (string, error)
	ContainerStatus(ctx context.Context, id string) (ContainerStatus, string, error)
	Publish(ctx context.Context, creationID string) (mediaID string, err error)
	Permalink(ctx context.Context, mediaID string) (string, error)
}

// ClientConfig configures an HTTPClient.
type ClientConfig struct {
	Doer       graph.Doer
	Profile    Profile
	Token      string
	IGUserID   string
	APIVersion string // optional; defaults to DefaultAPIVersion ("v22.0")
	BaseURL    string // optional override for local fake server tests; defaults to https://<Profile.Host>
	Clock         clock.Clock
	Policy        *graph.RetryPolicy
	DMRateLimiter *DMRateLimiter
	AppSecret     string
}

// HTTPClient implements Client on top of *graph.Client.
type HTTPClient struct {
	graph     *graph.Client
	profile   Profile
	token     string
	igUserID  string
	clk       clock.Clock
	dmLimiter *DMRateLimiter
}

var (
	_ Client    = (*HTTPClient)(nil)
	_ Publisher = (*HTTPClient)(nil)
)

// NewClient creates an HTTPClient bound to cfg.Profile's host and cfg.Token.
func NewClient(cfg ClientConfig) *HTTPClient {
	baseURL := strings.TrimSpace(cfg.BaseURL)
	if baseURL == "" {
		baseURL = BaseURLForHost(cfg.Profile.Host)
	}
	ver := strings.TrimSpace(cfg.APIVersion)
	if ver == "" {
		ver = DefaultAPIVersion
	}
	clk := cfg.Clock
	if clk == nil {
		clk = clock.Real{}
	}
	dmLimiter := cfg.DMRateLimiter
	if dmLimiter == nil {
		dmLimiter = NewDMRateLimiter(clk)
	}
	return &HTTPClient{
		graph: &graph.Client{
			Doer:      cfg.Doer,
			BaseURL:   baseURL,
			Version:   ver,
			Clock:     clk,
			Policy:    cfg.Policy,
			AppSecret: cfg.AppSecret,
		},
		profile:   cfg.Profile,
		token:     cfg.Token,
		igUserID:  strings.TrimSpace(cfg.IGUserID),
		clk:       clk,
		dmLimiter: dmLimiter,
	}
}

// Profile returns the auth profile bound to this client.
func (c *HTTPClient) Profile() Profile {
	return c.profile
}

func (c *HTTPClient) userSegment() string {
	if c.igUserID != "" {
		return c.igUserID
	}
	return "me"
}

// Me fetches the authenticated IG user's profile.
func (c *HTTPClient) Me(ctx context.Context) (Me, error) {
	return c.MeByID(ctx, c.userSegment())
}

// MeByID fetches GET /{v}/{igUserID}?fields=... and maps error code 10 to account_ineligible.
func (c *HTTPClient) MeByID(ctx context.Context, igUserID string) (Me, error) {
	seg := strings.TrimSpace(igUserID)
	if seg == "" {
		seg = "me"
	}
	q := url.Values{}
	q.Set("fields", strings.Join(MeFields, ","))
	var out Me
	if err := c.graph.Get(ctx, seg, c.token, q, &out); err != nil {
		return Me{}, mapIGPersonalError(err)
	}
	return out, nil
}

// AssignedAccounts fetches GET /{v}/me/assigned_instagram_accounts (unified profile).
func (c *HTTPClient) AssignedAccounts(ctx context.Context) ([]AccountRef, error) {
	var resp struct {
		Data []AccountRef `json:"data"`
	}
	if err := c.graph.Get(ctx, "me/assigned_instagram_accounts", c.token, nil, &resp); err != nil {
		return nil, mapIGPersonalError(err)
	}
	if resp.Data == nil {
		resp.Data = []AccountRef{}
	}
	return resp.Data, nil
}

// PageAccounts discovers Instagram accounts linked to the user's Facebook Pages (fb_login_page profile).
func (c *HTTPClient) PageAccounts(ctx context.Context) ([]AccountRef, error) {
	var pagesResp struct {
		Data []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"data"`
	}
	if err := c.graph.Get(ctx, "me/accounts", c.token, nil, &pagesResp); err != nil {
		return nil, mapIGPersonalError(err)
	}

	out := make([]AccountRef, 0, len(pagesResp.Data))
	for _, p := range pagesResp.Data {
		if strings.TrimSpace(p.ID) == "" {
			continue
		}
		q := url.Values{}
		q.Set("fields", "instagram_business_account")
		var linkResp struct {
			ID                       string `json:"id"`
			InstagramBusinessAccount *struct {
				ID string `json:"id"`
			} `json:"instagram_business_account,omitempty"`
		}
		if err := c.graph.Get(ctx, p.ID, c.token, q, &linkResp); err != nil {
			return nil, mapIGPersonalError(err)
		}
		if linkResp.InstagramBusinessAccount != nil && strings.TrimSpace(linkResp.InstagramBusinessAccount.ID) != "" {
			out = append(out, AccountRef{
				ID:       strings.TrimSpace(linkResp.InstagramBusinessAccount.ID),
				PageID:   p.ID,
				PageName: p.Name,
			})
		}
	}
	return out, nil
}

// ListMedia fetches one page of media from GET /{v}/{ig-user-id}/media.
func (c *HTTPClient) ListMedia(ctx context.Context, limit int, after string) (Page[Media], error) {
	q := url.Values{}
	q.Set("fields", strings.Join(MediaFields, ","))
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if strings.TrimSpace(after) != "" {
		q.Set("after", strings.TrimSpace(after))
	}
	var raw json.RawMessage
	if err := c.graph.Get(ctx, c.userSegment()+"/media", c.token, q, &raw); err != nil {
		return Page[Media]{}, mapIGPersonalError(err)
	}
	return DecodeMedia(raw)
}

// DebugToken inspects inputToken via GET /{v}/debug_token.
func (c *HTTPClient) DebugToken(ctx context.Context, inputToken string) (TokenDebug, error) {
	q := url.Values{}
	tok := strings.TrimSpace(inputToken)
	if tok == "" {
		tok = c.token
	}
	if tok != "" {
		q.Set("input_token", tok)
	}
	var resp struct {
		Data TokenDebug `json:"data"`
	}
	if err := c.graph.Get(ctx, "debug_token", c.token, q, &resp); err != nil {
		return TokenDebug{}, err
	}
	return resp.Data, nil
}

// ExchangeCode exchanges an OAuth authorization code via POST /{v}/oauth/access_token.
func (c *HTTPClient) ExchangeCode(ctx context.Context, req ExchangeCodeRequest) (LongLivedToken, error) {
	grantType := strings.TrimSpace(req.GrantType)
	if grantType == "" {
		grantType = "authorization_code"
	}
	form := url.Values{}
	form.Set("client_id", req.ClientID)
	form.Set("client_secret", req.ClientSecret)
	form.Set("grant_type", grantType)
	form.Set("redirect_uri", req.RedirectURI)
	form.Set("code", req.Code)
	var out LongLivedToken
	if err := c.graph.Post(ctx, "oauth/access_token", "", nil, form, &out); err != nil {
		return LongLivedToken{}, err
	}
	return out, nil
}

// ExchangeLongLived exchanges a short-lived token for a 60-day long-lived token.
func (c *HTTPClient) ExchangeLongLived(ctx context.Context, shortToken, clientSecret string) (LongLivedToken, error) {
	q := url.Values{}
	if c.profile.Name == "ig_login" {
		q.Set("grant_type", "ig_exchange_token")
		if clientSecret != "" {
			q.Set("client_secret", clientSecret)
		}
		var out LongLivedToken
		if err := c.graph.Get(ctx, "access_token", shortToken, q, &out); err != nil {
			return LongLivedToken{}, err
		}
		return out, nil
	}
	q.Set("grant_type", "fb_exchange_token")
	q.Set("fb_exchange_token", shortToken)
	if clientSecret != "" {
		q.Set("client_secret", clientSecret)
	}
	var out LongLivedToken
	if err := c.graph.Get(ctx, "oauth/access_token", shortToken, q, &out); err != nil {
		return LongLivedToken{}, err
	}
	return out, nil
}

// RefreshToken refreshes a long-lived Instagram Login token via GET /{v}/refresh_access_token.
func (c *HTTPClient) RefreshToken(ctx context.Context) (LongLivedToken, error) {
	q := url.Values{}
	q.Set("grant_type", "ig_refresh_token")
	var out LongLivedToken
	if err := c.graph.Get(ctx, "refresh_access_token", c.token, q, &out); err != nil {
		return LongLivedToken{}, err
	}
	return out, nil
}

// PublishingLimit fetches GET /{v}/{ig-user-id}/content_publishing_limit?fields=config,quota_usage.
func (c *HTTPClient) PublishingLimit(ctx context.Context) (PublishingLimit, error) {
	q := url.Values{}
	q.Set("fields", "config,quota_usage")
	var raw json.RawMessage
	if err := c.graph.Get(ctx, c.userSegment()+"/content_publishing_limit", c.token, q, &raw); err != nil {
		return PublishingLimit{}, mapIGPersonalError(err)
	}
	out, err := DecodePublishingLimit(raw)
	if err != nil {
		return PublishingLimit{}, err
	}
	out.FetchedAt = c.clk.Now().UTC()
	return out, nil
}

// CreateContainer sends POST /{v}/{ig-user-id}/media and returns the container ID.
func (c *HTTPClient) CreateContainer(ctx context.Context, s ContainerSpec) (string, error) {
	form := url.Values{}
	if mt := strings.TrimSpace(s.MediaType); mt != "" {
		form.Set("media_type", mt)
	}
	if u := strings.TrimSpace(s.ImageURL); u != "" {
		form.Set("image_url", u)
	}
	if u := strings.TrimSpace(s.VideoURL); u != "" {
		form.Set("video_url", u)
	}
	if s.Caption != "" {
		form.Set("caption", s.Caption)
	}
	if s.AltText != "" {
		form.Set("alt_text", s.AltText)
	}
	if u := strings.TrimSpace(s.CoverURL); u != "" {
		form.Set("cover_url", u)
	}
	if s.IsCarouselItem {
		form.Set("is_carousel_item", "true")
	}
	if len(s.Children) > 0 {
		form.Set("children", strings.Join(s.Children, ","))
	}
	if s.ShareToFeed != nil {
		form.Set("share_to_feed", strconv.FormatBool(*s.ShareToFeed))
	}
	if s.TrialParams != nil {
		b, err := json.Marshal(s.TrialParams)
		if err != nil {
			return "", fmt.Errorf("instagram: marshal trial_params: %w", err)
		}
		form.Set("trial_params", string(b))
	}
	if len(s.Collaborators) > 0 {
		b, err := json.Marshal(s.Collaborators)
		if err != nil {
			return "", fmt.Errorf("instagram: marshal collaborators: %w", err)
		}
		form.Set("collaborators", string(b))
	}
	if len(s.UserTags) > 0 {
		b, err := json.Marshal(s.UserTags)
		if err != nil {
			return "", fmt.Errorf("instagram: marshal user_tags: %w", err)
		}
		form.Set("user_tags", string(b))
	}
	if loc := strings.TrimSpace(s.LocationID); loc != "" {
		form.Set("location_id", loc)
	}
	if s.ThumbOffset != nil {
		form.Set("thumb_offset", strconv.Itoa(*s.ThumbOffset))
	}
	if s.IsAIGenerated {
		form.Set("is_ai_generated", "true")
	}
	if s.IsPaidPartnership {
		form.Set("is_paid_partnership", "true")
	}
	if len(s.BrandedContentSponsorIDs) > 0 {
		b, err := json.Marshal(s.BrandedContentSponsorIDs)
		if err != nil {
			return "", fmt.Errorf("instagram: marshal branded_content_sponsor_ids: %w", err)
		}
		form.Set("branded_content_sponsor_ids", string(b))
	}

	var resp struct {
		ID string `json:"id"`
	}
	if err := c.graph.Post(ctx, c.userSegment()+"/media", c.token, nil, form, &resp); err != nil {
		return "", mapIGPersonalError(err)
	}
	id := strings.TrimSpace(resp.ID)
	if id == "" {
		return "", errs.New(errs.CodeUpstreamError, "instagram container create response missing id")
	}
	return id, nil
}

// ContainerStatus fetches GET /{v}/{container-id}?fields=id,status_code,status.
func (c *HTTPClient) ContainerStatus(ctx context.Context, id string) (ContainerStatus, string, error) {
	cid := strings.TrimSpace(id)
	if cid == "" {
		return "", "", errs.InvalidArgument("container_id", "container id is required")
	}
	q := url.Values{}
	q.Set("fields", "id,status_code,status")
	var resp struct {
		ID         string `json:"id"`
		StatusCode string `json:"status_code"`
		Status     string `json:"status"`
	}
	if err := c.graph.Get(ctx, cid, c.token, q, &resp); err != nil {
		return "", "", mapIGPersonalError(err)
	}
	return ContainerStatus(strings.ToUpper(strings.TrimSpace(resp.StatusCode))), strings.TrimSpace(resp.Status), nil
}

// Publish sends POST /{v}/{ig-user-id}/media_publish?creation_id=<creationID>.
// Non-GET requests are never retried by graph.Client.
func (c *HTTPClient) Publish(ctx context.Context, creationID string) (string, error) {
	cid := strings.TrimSpace(creationID)
	if cid == "" {
		return "", errs.InvalidArgument("creation_id", "creation_id is required")
	}
	form := url.Values{}
	form.Set("creation_id", cid)
	var resp struct {
		ID string `json:"id"`
	}
	if err := c.graph.Post(ctx, c.userSegment()+"/media_publish", c.token, nil, form, &resp); err != nil {
		return "", mapIGPersonalError(err)
	}
	id := strings.TrimSpace(resp.ID)
	if id == "" {
		return "", errs.New(errs.CodeUpstreamError, "instagram media_publish response missing id")
	}
	return id, nil
}

// Permalink fetches GET /{v}/{media-id}?fields=id,permalink.
func (c *HTTPClient) Permalink(ctx context.Context, mediaID string) (string, error) {
	mid := strings.TrimSpace(mediaID)
	if mid == "" {
		return "", errs.InvalidArgument("media_id", "media id is required")
	}
	q := url.Values{}
	q.Set("fields", "id,permalink")
	var resp struct {
		ID        string `json:"id"`
		Permalink string `json:"permalink"`
	}
	if err := c.graph.Get(ctx, mid, c.token, q, &resp); err != nil {
		return "", mapIGPersonalError(err)
	}
	return strings.TrimSpace(resp.Permalink), nil
}

func mapIGPersonalError(err error) error {
	e, ok := errs.As(err)
	if !ok {
		return err
	}
	if e.Upstream != nil && e.Upstream.Code == 10 {
		return errs.New(
			errs.CodeAccountIneligible,
			fmt.Sprintf("Instagram account is ineligible: %s", e.Upstream.Message),
			errs.WithHint("convert the account to a professional account"),
			errs.WithUpstream(*e.Upstream),
		)
	}
	return err
}

func (c *HTTPClient) commentsScopeName() string {
	if c.profile.Name == "ig_login" {
		return "instagram_business_manage_comments"
	}
	return "instagram_manage_comments"
}

func (c *HTTPClient) insightsScopeName() string {
	if c.profile.Name == "ig_login" {
		return "instagram_business_manage_insights"
	}
	return "instagram_manage_insights"
}

func mapIGScopeError(err error, requiredScope string) error {
	e, ok := errs.As(err)
	if !ok {
		return err
	}
	if e.Code == errs.CodeMissingScope || (e.Upstream != nil && (e.Upstream.Code == 10 || e.Upstream.Code == 200)) {
		opts := []errs.Option{
			errs.WithDetails{"scope": requiredScope},
			errs.WithHint(fmt.Sprintf("grant missing scope(s): %s", requiredScope)),
		}
		if e.Upstream != nil {
			opts = append(opts, errs.WithUpstream(*e.Upstream))
		}
		return errs.New(
			errs.CodeMissingScope,
			fmt.Sprintf("Instagram account is missing required permission %s", requiredScope),
			opts...,
		)
	}
	return err
}

// ListComments fetches one page of top-level comments from GET /{v}/{media-id}/comments.
func (c *HTTPClient) ListComments(ctx context.Context, mediaID string, limit int, after string) (CommentsPage, error) {
	mid := strings.TrimSpace(mediaID)
	if mid == "" {
		return CommentsPage{}, errs.InvalidArgument("media_id", "media_id is required")
	}
	q := url.Values{}
	q.Set("fields", strings.Join(CommentFields, ","))
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if strings.TrimSpace(after) != "" {
		q.Set("after", strings.TrimSpace(after))
	}
	var raw json.RawMessage
	if err := c.graph.Get(ctx, mid+"/comments", c.token, q, &raw); err != nil {
		return CommentsPage{}, mapIGScopeError(err, c.commentsScopeName())
	}
	return DecodeComments(raw)
}

// GetComment fetches a single Instagram comment from GET /{v}/{comment-id}.
func (c *HTTPClient) GetComment(ctx context.Context, commentID string) (Comment, error) {
	cid := strings.TrimSpace(commentID)
	if cid == "" {
		return Comment{}, errs.InvalidArgument("comment_id", "comment_id is required")
	}
	q := url.Values{}
	q.Set("fields", strings.Join(CommentGetFields, ","))
	var raw json.RawMessage
	if err := c.graph.Get(ctx, cid, c.token, q, &raw); err != nil {
		return Comment{}, mapIGScopeError(err, c.commentsScopeName())
	}
	return DecodeComment(raw)
}

// ListReplies fetches replies under a comment via GET /{v}/{comment-id}/replies.
func (c *HTTPClient) ListReplies(ctx context.Context, commentID string) ([]Comment, error) {
	cid := strings.TrimSpace(commentID)
	if cid == "" {
		return nil, errs.InvalidArgument("comment_id", "comment_id is required")
	}
	var all []Comment
	after := ""
	for pageNum := 0; pageNum < 20; pageNum++ {
		q := url.Values{}
		q.Set("fields", strings.Join(CommentGetFields, ","))
		q.Set("limit", "50")
		if after != "" {
			q.Set("after", after)
		}
		var raw json.RawMessage
		if err := c.graph.Get(ctx, cid+"/replies", c.token, q, &raw); err != nil {
			return nil, mapIGScopeError(err, c.commentsScopeName())
		}
		page, err := DecodeComments(raw)
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if page.After == "" {
			break
		}
		after = page.After
	}
	if all == nil {
		all = []Comment{}
	}
	return all, nil
}

// ReplyComment posts a reply to a top-level comment via POST /{v}/{comment-id}/replies.
// Non-GET requests are never retried by graph.Client.
func (c *HTTPClient) ReplyComment(ctx context.Context, commentID, text string) (string, error) {
	cid := strings.TrimSpace(commentID)
	if cid == "" {
		return "", errs.InvalidArgument("comment_id", "comment_id is required")
	}
	form := url.Values{}
	form.Set("message", text)
	var resp struct {
		ID string `json:"id"`
	}
	if err := c.graph.Post(ctx, cid+"/replies", c.token, nil, form, &resp); err != nil {
		return "", mapIGScopeError(err, c.commentsScopeName())
	}
	id := strings.TrimSpace(resp.ID)
	if id == "" {
		return "", errs.New(errs.CodeUpstreamError, "instagram comment reply response missing id")
	}
	return id, nil
}

// CreateComment posts a top-level comment on an Instagram media object via POST /{v}/{media-id}/comments.
func (c *HTTPClient) CreateComment(ctx context.Context, mediaID, text string) (string, error) {
	mid := strings.TrimSpace(mediaID)
	if mid == "" {
		return "", errs.InvalidArgument("media_id", "media_id is required")
	}
	form := url.Values{}
	form.Set("message", text)
	var resp struct {
		ID string `json:"id"`
	}
	if err := c.graph.Post(ctx, mid+"/comments", c.token, nil, form, &resp); err != nil {
		return "", mapIGScopeError(err, c.commentsScopeName())
	}
	id := strings.TrimSpace(resp.ID)
	if id == "" {
		return "", errs.New(errs.CodeUpstreamError, "instagram comment create response missing id")
	}
	return id, nil
}

// HideComment hides or unhides an Instagram comment via POST /{v}/{comment-id}?hide=<bool>.
func (c *HTTPClient) HideComment(ctx context.Context, commentID string, hide bool) error {
	cid := strings.TrimSpace(commentID)
	if cid == "" {
		return errs.InvalidArgument("comment_id", "comment_id is required")
	}
	q := url.Values{}
	q.Set("hide", strconv.FormatBool(hide))
	var resp struct {
		Success bool `json:"success"`
	}
	if err := c.graph.Post(ctx, cid, c.token, q, nil, &resp); err != nil {
		return mapIGScopeError(err, c.commentsScopeName())
	}
	return nil
}

// DeleteComment permanently deletes an Instagram comment via DELETE /{v}/{comment-id}.
func (c *HTTPClient) DeleteComment(ctx context.Context, commentID string) error {
	cid := strings.TrimSpace(commentID)
	if cid == "" {
		return errs.InvalidArgument("comment_id", "comment_id is required")
	}
	var resp struct {
		Success bool `json:"success"`
	}
	if err := c.graph.Delete(ctx, cid, c.token, nil, &resp); err != nil {
		return mapIGScopeError(err, c.commentsScopeName())
	}
	return nil
}

// GetInsights validates req against the metric allowlist and date bounds, then fetches
// media or account insights using the fault-isolated bounded-parallel engine.
func (c *HTTPClient) GetInsights(ctx context.Context, igUserID string, req InsightsRequest) (Insights, error) {
	return c.FetchInsights(ctx, igUserID, req)
}
