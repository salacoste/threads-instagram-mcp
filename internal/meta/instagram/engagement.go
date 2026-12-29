package instagram

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

// MaxPrivateReplyBytes is Meta's maximum UTF-8 byte length for a private reply DM (STORY-23-01).
const MaxPrivateReplyBytes = 1000

// CollabInviteFields is the default field list requested for GET /{v}/{ig}/collaboration_invites.
var CollabInviteFields = []string{
	"media_id",
	"media_owner_username",
	"caption",
	"media_url",
}

// CollabInvite represents a pending Instagram collaboration invite (STORY-23-03).
type CollabInvite struct {
	MediaID            string `json:"media_id"`
	MediaOwnerUsername string `json:"media_owner_username,omitempty"`
	Caption            string `json:"caption,omitempty"`
	MediaURL           string `json:"media_url,omitempty"`
}

// CollabInvitesPage is a cursor-paginated page of Instagram collaboration invites.
type CollabInvitesPage = Page[CollabInvite]

// EngagementClient exposes Instagram engagement actions for EPIC-23:
// private replies (comment-to-DM), comment toggling, media deletion, and collaboration invites.
type EngagementClient interface {
	SendPrivateReply(ctx context.Context, dmBase, commentID, text string) (string, error)
	SetCommentsEnabled(ctx context.Context, mediaID string, enabled bool) error
	DeleteMedia(ctx context.Context, mediaID string) error
	GetMediaSummary(ctx context.Context, mediaID string) (Media, error)
	ListCollabInvites(ctx context.Context, igUserID string, limit int, after string) (CollabInvitesPage, error)
	RespondCollabInvite(ctx context.Context, igUserID, mediaID string, accept bool) error
}

var _ EngagementClient = (*HTTPClient)(nil)

func (c *HTTPClient) publishScopeName() string {
	if c.profile.Name == "ig_login" {
		return "instagram_business_content_publish"
	}
	return "instagram_content_publish"
}

type privateReplyRecipient struct {
	CommentID string `json:"comment_id"`
}

type privateReplyPayload struct {
	Recipient privateReplyRecipient `json:"recipient"`
	Message   dmSendMessage         `json:"message"`
}

// SendPrivateReply sends a comment-to-DM private reply via POST /{v}/{dmBase}/messages
// with body {recipient: {comment_id}, message: {text}}, paced by the per-account 2/s
// DMRateLimiter (STORY-23-01).
func (c *HTTPClient) SendPrivateReply(ctx context.Context, dmBase, commentID, text string) (string, error) {
	cid := strings.TrimSpace(commentID)
	if cid == "" {
		return "", errs.InvalidArgument("comment_id", "comment_id is required")
	}
	if strings.TrimSpace(text) == "" {
		return "", errs.InvalidArgument("text", "private reply text must not be empty")
	}
	if len(text) > MaxPrivateReplyBytes {
		return "", errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("private reply text exceeds %d UTF-8 bytes", MaxPrivateReplyBytes),
			errs.WithDetails{
				"field":  "text",
				"limit":  MaxPrivateReplyBytes,
				"actual": len(text),
			},
		)
	}

	seg := strings.TrimSpace(dmBase)
	if seg == "" {
		seg = c.userSegment()
	}

	if err := c.dmLimiter.Wait(ctx, seg); err != nil {
		return "", err
	}

	payload := privateReplyPayload{
		Recipient: privateReplyRecipient{CommentID: cid},
		Message:   dmSendMessage{Text: text},
	}

	var resp struct {
		RecipientID string `json:"recipient_id"`
		MessageID   string `json:"message_id"`
	}
	if err := c.graph.PostJSON(ctx, seg+"/messages", c.token, nil, payload, &resp); err != nil {
		return "", mapIGDMError(err, c.messagingScopeName())
	}
	id := strings.TrimSpace(resp.MessageID)
	if id == "" {
		return "", errs.New(errs.CodeUpstreamError, "instagram private reply response missing message_id")
	}
	return id, nil
}

// SetCommentsEnabled enables or disables comments on an Instagram media item via
// POST /{v}/{mediaID}?comment_enabled=<true|false> (STORY-23-02).
func (c *HTTPClient) SetCommentsEnabled(ctx context.Context, mediaID string, enabled bool) error {
	mid := strings.TrimSpace(mediaID)
	if mid == "" {
		return errs.InvalidArgument("media_id", "media_id is required")
	}
	q := url.Values{}
	q.Set("comment_enabled", strconv.FormatBool(enabled))
	var resp struct {
		Success bool `json:"success"`
	}
	if err := c.graph.Post(ctx, mid, c.token, q, nil, &resp); err != nil {
		return mapIGScopeError(err, c.commentsScopeName())
	}
	return nil
}

// DeleteMedia permanently deletes an Instagram media item via DELETE /{v}/{mediaID}
// (STORY-23-02).
func (c *HTTPClient) DeleteMedia(ctx context.Context, mediaID string) error {
	mid := strings.TrimSpace(mediaID)
	if mid == "" {
		return errs.InvalidArgument("media_id", "media_id is required")
	}
	var resp struct {
		Success bool `json:"success"`
	}
	if err := c.graph.Delete(ctx, mid, c.token, nil, &resp); err != nil {
		return mapIGScopeError(err, c.publishScopeName())
	}
	return nil
}

// GetMediaSummary fetches a single Instagram media item's core metadata via
// GET /{v}/{mediaID}?fields=id,media_type,media_product_type,caption,permalink,timestamp,media_url,thumbnail_url.
// Used for ig_delete_media pre-flight confirmation previews and U35 post-error existence probes.
func (c *HTTPClient) GetMediaSummary(ctx context.Context, mediaID string) (Media, error) {
	mid := strings.TrimSpace(mediaID)
	if mid == "" {
		return Media{}, errs.InvalidArgument("media_id", "media_id is required")
	}
	q := url.Values{}
	q.Set("fields", "id,media_type,media_product_type,caption,permalink,timestamp,media_url,thumbnail_url")
	var raw rawMediaItem
	if err := c.graph.Get(ctx, mid, c.token, q, &raw); err != nil {
		return Media{}, mapIGPersonalError(err)
	}
	ts, err := parseMetaTimestamp(raw.Timestamp)
	if err != nil {
		return Media{}, fmt.Errorf("instagram: decode media %q timestamp: %w", raw.ID, err)
	}
	return Media{
		ID:               strings.TrimSpace(raw.ID),
		MediaType:        raw.MediaType,
		MediaProductType: raw.MediaProductType,
		Caption:          raw.Caption,
		Permalink:        raw.Permalink,
		MediaURL:         raw.MediaURL,
		ThumbnailURL:     raw.ThumbnailURL,
		Timestamp:        ts,
	}, nil
}

type rawCollabInvitesList struct {
	Data   []CollabInvite `json:"data"`
	Paging *rawPaging     `json:"paging,omitempty"`
}

// DecodeCollabInvites decodes a raw GET /{v}/{ig}/collaboration_invites JSON response
// into a cursor-paginated CollabInvitesPage without exposing Meta's raw paging.next URL.
func DecodeCollabInvites(raw []byte) (CollabInvitesPage, error) {
	var resp rawCollabInvitesList
	if err := json.Unmarshal(raw, &resp); err != nil {
		return CollabInvitesPage{}, fmt.Errorf("instagram: decode collaboration_invites: %w", err)
	}
	items := resp.Data
	if items == nil {
		items = []CollabInvite{}
	}
	after := ""
	if resp.Paging != nil && resp.Paging.Next != "" && resp.Paging.Cursors != nil {
		after = resp.Paging.Cursors.After
	}
	return CollabInvitesPage{
		Items: items,
		After: after,
	}, nil
}

// ListCollabInvites fetches one page of pending Instagram collaboration invites via
// GET /{v}/{igUserID}/collaboration_invites (STORY-23-03).
func (c *HTTPClient) ListCollabInvites(ctx context.Context, igUserID string, limit int, after string) (CollabInvitesPage, error) {
	seg := strings.TrimSpace(igUserID)
	if seg == "" {
		seg = c.userSegment()
	}
	q := url.Values{}
	q.Set("fields", strings.Join(CollabInviteFields, ","))
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if strings.TrimSpace(after) != "" {
		q.Set("after", strings.TrimSpace(after))
	}
	var raw json.RawMessage
	if err := c.graph.Get(ctx, seg+"/collaboration_invites", c.token, q, &raw); err != nil {
		return CollabInvitesPage{}, mapIGPersonalError(err)
	}
	return DecodeCollabInvites(raw)
}

type collabRespondPayload struct {
	MediaID string `json:"media_id"`
	Accept  bool   `json:"accept"`
}

// RespondCollabInvite accepts or declines an Instagram collaboration invite via
// POST /{v}/{igUserID}/collaboration_invites with {media_id, accept} (STORY-23-03).
func (c *HTTPClient) RespondCollabInvite(ctx context.Context, igUserID, mediaID string, accept bool) error {
	mid := strings.TrimSpace(mediaID)
	if mid == "" {
		return errs.InvalidArgument("media_id", "media_id is required")
	}
	seg := strings.TrimSpace(igUserID)
	if seg == "" {
		seg = c.userSegment()
	}
	payload := collabRespondPayload{
		MediaID: mid,
		Accept:  accept,
	}
	var resp struct {
		Success bool `json:"success"`
	}
	if err := c.graph.PostJSON(ctx, seg+"/collaboration_invites", c.token, nil, payload, &resp); err != nil {
		return mapIGScopeError(err, c.publishScopeName())
	}
	return nil
}
