package instagram

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

// DiscoveryClient exposes Instagram discovery, hashtag, mentions, and single-media
// Graph API endpoints (STORY-22-01, STORY-22-02, STORY-22-03).
// It is kept separate from Client so existing Client mocks remain backward-compatible.
type DiscoveryClient interface {
	BusinessDiscovery(ctx context.Context, igUserID, username string, mediaLimit int, after string) (BusinessDiscoveryResult, error)
	GetMedia(ctx context.Context, mediaID string) (MediaDetail, error)
	SearchHashtag(ctx context.Context, igUserID, normalizedTag string) (HashtagSearchResult, error)
	GetHashtagMedia(ctx context.Context, igUserID, hashtagID, kind string, limit int, after string) (Page[HashtagMedia], error)
	ListTags(ctx context.Context, igUserID string, limit int, after string) (Page[TaggedMedia], error)
	GetMentionedMedia(ctx context.Context, igUserID, mediaID string) (MentionedMedia, error)
	GetMentionedComment(ctx context.Context, igUserID, commentID string) (MentionedComment, error)
}

var _ DiscoveryClient = (*HTTPClient)(nil)

// BusinessDiscoveryMedia is one media item returned inside a business_discovery response.
type BusinessDiscoveryMedia struct {
	ID               string
	Caption          string
	MediaType        string
	MediaProductType string
	Permalink        string
	Timestamp        time.Time
	LikeCount        *int
	CommentsCount    *int
}

// BusinessDiscoveryResult is the decoded response of GET /{v}/{ig}?fields=business_discovery.username({u}){...}.
type BusinessDiscoveryResult struct {
	ID                string
	Username          string
	Name              string
	Biography         string
	Website           string
	FollowersCount    int
	FollowsCount      int
	MediaCount        int
	ProfilePictureURL string
	Media             []BusinessDiscoveryMedia
	After             string
	FallbackUsed      bool
}

// MediaChild is one child item of a carousel returned by GetMedia.
type MediaChild struct {
	ID           string
	MediaType    string
	MediaURL     string
	ThumbnailURL string
}

// MediaDetail is the decoded response of GET /{v}/{media_id}?fields=... (STORY-22-01 / FR-209).
type MediaDetail struct {
	ID               string
	MediaType        string
	MediaProductType string
	Caption          string
	Permalink        string
	Timestamp        time.Time
	MediaURL         string
	ThumbnailURL     string
	LikeCount        *int
	CommentsCount    *int
	Children         []MediaChild
	FallbackUsed     bool
}

// HashtagSearchResult is the decoded response of GET /{v}/ig_hashtag_search.
type HashtagSearchResult struct {
	ID   string
	Name string
}

// HashtagMedia is one media item returned by GET /{v}/{hashtag_id}/{top_media|recent_media}.
type HashtagMedia struct {
	ID               string
	Caption          string
	MediaType        string
	MediaProductType string
	Permalink        string
	Timestamp        time.Time
	MediaURL         string
	LikeCount        *int
	CommentsCount    *int
	ChildrenCount    int
}

// TaggedMedia is one media item returned by GET /{v}/{ig}/tags.
type TaggedMedia struct {
	ID               string
	Caption          string
	MediaType        string
	MediaProductType string
	Permalink        string
	Timestamp        time.Time
	MediaURL         string
	Username         string
	LikeCount        *int
	CommentsCount    *int
}

// MentionedMedia is the decoded response of GET /{v}/{ig}?fields=mentioned_media.media_id({id}){...}.
type MentionedMedia struct {
	ID               string
	Caption          string
	MediaType        string
	MediaProductType string
	Permalink        string
	Timestamp        time.Time
	MediaURL         string
	Username         string
	LikeCount        *int
	CommentsCount    *int
}

// MentionedCommentMedia is the parent media summary nested under a mentioned_comment.
type MentionedCommentMedia struct {
	ID        string
	MediaType string
	Permalink string
	Caption   string
	Timestamp time.Time
}

// MentionedComment is the decoded response of GET /{v}/{ig}?fields=mentioned_comment.comment_id({id}){...}.
type MentionedComment struct {
	ID        string
	Text      string
	Username  string
	Timestamp time.Time
	LikeCount *int
	Media     *MentionedCommentMedia
}

const (
	mediaDetailFullFields     = "id,media_type,media_product_type,caption,permalink,timestamp,media_url,thumbnail_url,like_count,comments_count,children{id,media_type,media_url,thumbnail_url}"
	mediaDetailStoryFields    = "id,media_type,media_product_type,caption,permalink,timestamp,media_url,thumbnail_url,children{id,media_type,media_url,thumbnail_url}"
	hashtagMediaFields        = "id,caption,media_type,media_product_type,permalink,timestamp,media_url,like_count,comments_count,children{id,media_type,media_url}"
	taggedMediaFields         = "id,caption,media_type,media_product_type,permalink,timestamp,media_url,username,like_count,comments_count"
	mentionedMediaSubFields   = "id,caption,media_type,media_product_type,permalink,timestamp,media_url,username,like_count,comments_count"
	mentionedCommentSubFields = "id,text,timestamp,username,like_count,media{id,media_type,permalink,caption,timestamp}"
)

func (c *HTTPClient) resolveUserSegment(igUserID string) string {
	if s := strings.TrimSpace(igUserID); s != "" {
		return s
	}
	return c.userSegment()
}

func isMetaErrorCode100(err error) bool {
	e, ok := errs.As(err)
	return ok && e != nil && e.Upstream != nil && e.Upstream.Code == 100
}

func validateGraphExpansionID(field, id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", errs.InvalidArgument(field, fmt.Sprintf("%s is required", field))
	}
	if strings.ContainsAny(id, " \t\r\n{}(),/?#&") {
		return "", errs.InvalidArgument(field, fmt.Sprintf("%s contains invalid characters", field))
	}
	return id, nil
}

func buildBusinessDiscoveryFields(username string, mediaLimit int, after string, minimal bool) string {
	var mediaPart string
	if mediaLimit > 0 {
		mediaSpec := fmt.Sprintf("media.limit(%d)", mediaLimit)
		if strings.TrimSpace(after) != "" {
			mediaSpec += fmt.Sprintf(".after(%s)", strings.TrimSpace(after))
		}
		if minimal {
			mediaPart = "," + mediaSpec + "{id,media_type,timestamp,like_count,comments_count}"
		} else {
			mediaPart = "," + mediaSpec + "{id,caption,media_type,media_product_type,permalink,timestamp,like_count,comments_count}"
		}
	}
	if minimal {
		return fmt.Sprintf("business_discovery.username(%s){followers_count,media_count%s}", username, mediaPart)
	}
	return fmt.Sprintf(
		"business_discovery.username(%s){id,username,name,biography,website,followers_count,follows_count,media_count,profile_picture_url%s}",
		username,
		mediaPart,
	)
}

// BusinessDiscovery looks up a public Instagram Business or Creator account via
// GET /{v}/{ig}?fields=business_discovery.username({u}){...}.
// On Meta error code 100 (field unavailable for target), it retries once with minimal safe fields.
func (c *HTTPClient) BusinessDiscovery(
	ctx context.Context,
	igUserID, username string,
	mediaLimit int,
	after string,
) (BusinessDiscoveryResult, error) {
	u := strings.TrimPrefix(strings.TrimSpace(username), "@")
	if u == "" {
		return BusinessDiscoveryResult{}, errs.InvalidArgument("username", "username is required")
	}
	if strings.ContainsAny(u, " \t\r\n{}(),/?#&") {
		return BusinessDiscoveryResult{}, errs.InvalidArgument("username", "username contains invalid characters")
	}
	if mediaLimit < 0 {
		mediaLimit = 10
	}

	seg := c.resolveUserSegment(igUserID)
	q := url.Values{}
	q.Set("fields", buildBusinessDiscoveryFields(u, mediaLimit, after, false))

	var raw json.RawMessage
	fallbackUsed := false
	if err := c.graph.Get(ctx, seg, c.token, q, &raw); err != nil {
		if !isMetaErrorCode100(err) {
			return BusinessDiscoveryResult{}, mapIGPersonalError(err)
		}
		// Automatic single retry with minimal safe fields on Meta error code 100 (FR-206).
		fallbackUsed = true
		qMin := url.Values{}
		qMin.Set("fields", buildBusinessDiscoveryFields(u, mediaLimit, after, true))
		if retryErr := c.graph.Get(ctx, seg, c.token, qMin, &raw); retryErr != nil {
			return BusinessDiscoveryResult{}, mapIGPersonalError(retryErr)
		}
	}

	res, err := decodeBusinessDiscovery(raw, u)
	if err != nil {
		return BusinessDiscoveryResult{}, err
	}
	res.FallbackUsed = fallbackUsed
	return res, nil
}

type rawBusinessDiscoveryMedia struct {
	ID               string `json:"id"`
	Caption          string `json:"caption,omitempty"`
	MediaType        string `json:"media_type"`
	MediaProductType string `json:"media_product_type,omitempty"`
	Permalink        string `json:"permalink,omitempty"`
	Timestamp        string `json:"timestamp,omitempty"`
	LikeCount        *int   `json:"like_count,omitempty"`
	CommentsCount    *int   `json:"comments_count,omitempty"`
}

type rawBusinessDiscoveryEnvelope struct {
	BusinessDiscovery *struct {
		ID                string `json:"id,omitempty"`
		Username          string `json:"username,omitempty"`
		Name              string `json:"name,omitempty"`
		Biography         string `json:"biography,omitempty"`
		Website           string `json:"website,omitempty"`
		FollowersCount    int    `json:"followers_count"`
		FollowsCount      int    `json:"follows_count"`
		MediaCount        int    `json:"media_count"`
		ProfilePictureURL string `json:"profile_picture_url,omitempty"`
		Media             *struct {
			Data   []rawBusinessDiscoveryMedia `json:"data"`
			Paging *rawPaging                  `json:"paging,omitempty"`
		} `json:"media,omitempty"`
	} `json:"business_discovery,omitempty"`
}

func decodeBusinessDiscovery(raw []byte, fallbackUsername string) (BusinessDiscoveryResult, error) {
	var env rawBusinessDiscoveryEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return BusinessDiscoveryResult{}, fmt.Errorf("instagram: decode business_discovery: %w", err)
	}
	if env.BusinessDiscovery == nil {
		return BusinessDiscoveryResult{}, errs.New(errs.CodeNotFound, "business_discovery response missing target profile")
	}
	bd := env.BusinessDiscovery
	uname := strings.TrimSpace(bd.Username)
	if uname == "" {
		uname = fallbackUsername
	}
	out := BusinessDiscoveryResult{
		ID:                strings.TrimSpace(bd.ID),
		Username:          uname,
		Name:              bd.Name,
		Biography:         bd.Biography,
		Website:           bd.Website,
		FollowersCount:    bd.FollowersCount,
		FollowsCount:      bd.FollowsCount,
		MediaCount:        bd.MediaCount,
		ProfilePictureURL: bd.ProfilePictureURL,
		Media:             []BusinessDiscoveryMedia{},
	}
	if bd.Media != nil {
		items := make([]BusinessDiscoveryMedia, 0, len(bd.Media.Data))
		for _, r := range bd.Media.Data {
			ts, err := parseMetaTimestamp(r.Timestamp)
			if err != nil {
				return BusinessDiscoveryResult{}, fmt.Errorf("instagram: decode business_discovery media %q timestamp: %w", r.ID, err)
			}
			items = append(items, BusinessDiscoveryMedia{
				ID:               r.ID,
				Caption:          r.Caption,
				MediaType:        r.MediaType,
				MediaProductType: r.MediaProductType,
				Permalink:        r.Permalink,
				Timestamp:        ts,
				LikeCount:        r.LikeCount,
				CommentsCount:    r.CommentsCount,
			})
		}
		out.Media = items
		if bd.Media.Paging != nil && bd.Media.Paging.Cursors != nil {
			// Nested business_discovery media edges often provide paging.cursors.after without paging.next.
			// Never expose paging.next.
			if bd.Media.Paging.Next != "" || (len(items) > 0 && strings.TrimSpace(bd.Media.Paging.Cursors.After) != "") {
				out.After = strings.TrimSpace(bd.Media.Paging.Cursors.After)
			}
		}
	}
	return out, nil
}

// GetMedia fetches a single Instagram media object via GET /{v}/{media_id}?fields=...
// If Meta rejects like_count/comments_count (e.g., on an active Story, code 100), it retries
// once omitting those fields (FR-209).
func (c *HTTPClient) GetMedia(ctx context.Context, mediaID string) (MediaDetail, error) {
	mid, err := validateGraphExpansionID("media_id", mediaID)
	if err != nil {
		return MediaDetail{}, err
	}

	q := url.Values{}
	q.Set("fields", mediaDetailFullFields)
	var raw json.RawMessage
	fallbackUsed := false
	if err := c.graph.Get(ctx, mid, c.token, q, &raw); err != nil {
		if !isMetaErrorCode100(err) {
			return MediaDetail{}, mapIGPersonalError(err)
		}
		fallbackUsed = true
		qStory := url.Values{}
		qStory.Set("fields", mediaDetailStoryFields)
		if retryErr := c.graph.Get(ctx, mid, c.token, qStory, &raw); retryErr != nil {
			return MediaDetail{}, mapIGPersonalError(retryErr)
		}
	}

	detail, err := decodeMediaDetail(raw)
	if err != nil {
		return MediaDetail{}, err
	}
	detail.FallbackUsed = fallbackUsed
	return detail, nil
}

type rawMediaDetail struct {
	ID               string `json:"id"`
	MediaType        string `json:"media_type"`
	MediaProductType string `json:"media_product_type,omitempty"`
	Caption          string `json:"caption,omitempty"`
	Permalink        string `json:"permalink,omitempty"`
	Timestamp        string `json:"timestamp,omitempty"`
	MediaURL         string `json:"media_url,omitempty"`
	ThumbnailURL     string `json:"thumbnail_url,omitempty"`
	LikeCount        *int   `json:"like_count,omitempty"`
	CommentsCount    *int   `json:"comments_count,omitempty"`
	Children         *struct {
		Data []struct {
			ID           string `json:"id"`
			MediaType    string `json:"media_type,omitempty"`
			MediaURL     string `json:"media_url,omitempty"`
			ThumbnailURL string `json:"thumbnail_url,omitempty"`
		} `json:"data,omitempty"`
	} `json:"children,omitempty"`
}

func decodeMediaDetail(raw []byte) (MediaDetail, error) {
	var r rawMediaDetail
	if err := json.Unmarshal(raw, &r); err != nil {
		return MediaDetail{}, fmt.Errorf("instagram: decode media detail: %w", err)
	}
	ts, err := parseMetaTimestamp(r.Timestamp)
	if err != nil {
		return MediaDetail{}, fmt.Errorf("instagram: decode media %q timestamp: %w", r.ID, err)
	}
	var children []MediaChild
	if r.Children != nil && len(r.Children.Data) > 0 {
		children = make([]MediaChild, 0, len(r.Children.Data))
		for _, ch := range r.Children.Data {
			children = append(children, MediaChild{
				ID:           ch.ID,
				MediaType:    ch.MediaType,
				MediaURL:     ch.MediaURL,
				ThumbnailURL: ch.ThumbnailURL,
			})
		}
	}
	return MediaDetail{
		ID:               r.ID,
		MediaType:        r.MediaType,
		MediaProductType: r.MediaProductType,
		Caption:          r.Caption,
		Permalink:        r.Permalink,
		Timestamp:        ts,
		MediaURL:         r.MediaURL,
		ThumbnailURL:     r.ThumbnailURL,
		LikeCount:        r.LikeCount,
		CommentsCount:    r.CommentsCount,
		Children:         children,
	}, nil
}

// SearchHashtag resolves a normalized hashtag to its Instagram hashtag ID via
// GET /{v}/ig_hashtag_search?user_id={ig}&q={tag} (FR-207).
func (c *HTTPClient) SearchHashtag(ctx context.Context, igUserID, normalizedTag string) (HashtagSearchResult, error) {
	tag := strings.TrimSpace(normalizedTag)
	if tag == "" {
		return HashtagSearchResult{}, errs.InvalidArgument("q", "hashtag query is required")
	}
	q := url.Values{}
	q.Set("user_id", c.resolveUserSegment(igUserID))
	q.Set("q", tag)

	var resp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := c.graph.Get(ctx, "ig_hashtag_search", c.token, q, &resp); err != nil {
		return HashtagSearchResult{}, mapIGPersonalError(err)
	}
	if len(resp.Data) == 0 || strings.TrimSpace(resp.Data[0].ID) == "" {
		return HashtagSearchResult{}, errs.New(errs.CodeNotFound, fmt.Sprintf("instagram hashtag %q not found", tag))
	}
	return HashtagSearchResult{
		ID:   strings.TrimSpace(resp.Data[0].ID),
		Name: tag,
	}, nil
}

// GetHashtagMedia fetches top_media or recent_media for a hashtag ID via
// GET /{v}/{hashtagID}/{top_media|recent_media}?user_id={ig}&fields=... (FR-207).
func (c *HTTPClient) GetHashtagMedia(
	ctx context.Context,
	igUserID, hashtagID, kind string,
	limit int,
	after string,
) (Page[HashtagMedia], error) {
	hid, err := validateGraphExpansionID("hashtag_id", hashtagID)
	if err != nil {
		return Page[HashtagMedia]{}, err
	}
	edge := ""
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "", "top":
		edge = "top_media"
	case "recent":
		edge = "recent_media"
	default:
		return Page[HashtagMedia]{}, errs.InvalidArgument("kind", "kind must be \"top\" or \"recent\"")
	}

	q := url.Values{}
	q.Set("user_id", c.resolveUserSegment(igUserID))
	q.Set("fields", hashtagMediaFields)
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if strings.TrimSpace(after) != "" {
		q.Set("after", strings.TrimSpace(after))
	}

	var raw json.RawMessage
	if err := c.graph.Get(ctx, hid+"/"+edge, c.token, q, &raw); err != nil {
		return Page[HashtagMedia]{}, mapIGPersonalError(err)
	}
	return decodeHashtagMediaPage(raw)
}

type rawHashtagMediaItem struct {
	ID               string `json:"id"`
	Caption          string `json:"caption,omitempty"`
	MediaType        string `json:"media_type"`
	MediaProductType string `json:"media_product_type,omitempty"`
	Permalink        string `json:"permalink,omitempty"`
	Timestamp        string `json:"timestamp,omitempty"`
	MediaURL         string `json:"media_url,omitempty"`
	LikeCount        *int   `json:"like_count,omitempty"`
	CommentsCount    *int   `json:"comments_count,omitempty"`
	Children         *struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data,omitempty"`
	} `json:"children,omitempty"`
}

func decodeHashtagMediaPage(raw []byte) (Page[HashtagMedia], error) {
	var resp struct {
		Data   []rawHashtagMediaItem `json:"data"`
		Paging *rawPaging            `json:"paging,omitempty"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return Page[HashtagMedia]{}, fmt.Errorf("instagram: decode hashtag media: %w", err)
	}
	items := make([]HashtagMedia, 0, len(resp.Data))
	for _, r := range resp.Data {
		ts, err := parseMetaTimestamp(r.Timestamp)
		if err != nil {
			return Page[HashtagMedia]{}, fmt.Errorf("instagram: decode hashtag media %q timestamp: %w", r.ID, err)
		}
		childrenCount := 0
		if r.Children != nil {
			childrenCount = len(r.Children.Data)
		}
		items = append(items, HashtagMedia{
			ID:               r.ID,
			Caption:          r.Caption,
			MediaType:        r.MediaType,
			MediaProductType: r.MediaProductType,
			Permalink:        r.Permalink,
			Timestamp:        ts,
			MediaURL:         r.MediaURL,
			LikeCount:        r.LikeCount,
			CommentsCount:    r.CommentsCount,
			ChildrenCount:    childrenCount,
		})
	}
	after := ""
	if resp.Paging != nil && resp.Paging.Next != "" && resp.Paging.Cursors != nil {
		after = strings.TrimSpace(resp.Paging.Cursors.After)
	}
	return Page[HashtagMedia]{Items: items, After: after}, nil
}

// ListTags fetches media where the IG account has been tagged via GET /{v}/{ig}/tags (FR-208).
func (c *HTTPClient) ListTags(ctx context.Context, igUserID string, limit int, after string) (Page[TaggedMedia], error) {
	q := url.Values{}
	q.Set("fields", taggedMediaFields)
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if strings.TrimSpace(after) != "" {
		q.Set("after", strings.TrimSpace(after))
	}
	var raw json.RawMessage
	if err := c.graph.Get(ctx, c.resolveUserSegment(igUserID)+"/tags", c.token, q, &raw); err != nil {
		return Page[TaggedMedia]{}, mapIGPersonalError(err)
	}
	return decodeTaggedMediaPage(raw)
}

type rawTaggedMediaItem struct {
	ID               string `json:"id"`
	Caption          string `json:"caption,omitempty"`
	MediaType        string `json:"media_type"`
	MediaProductType string `json:"media_product_type,omitempty"`
	Permalink        string `json:"permalink,omitempty"`
	Timestamp        string `json:"timestamp,omitempty"`
	MediaURL         string `json:"media_url,omitempty"`
	Username         string `json:"username,omitempty"`
	LikeCount        *int   `json:"like_count,omitempty"`
	CommentsCount    *int   `json:"comments_count,omitempty"`
}

func decodeTaggedMediaPage(raw []byte) (Page[TaggedMedia], error) {
	var resp struct {
		Data   []rawTaggedMediaItem `json:"data"`
		Paging *rawPaging           `json:"paging,omitempty"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return Page[TaggedMedia]{}, fmt.Errorf("instagram: decode tags: %w", err)
	}
	items := make([]TaggedMedia, 0, len(resp.Data))
	for _, r := range resp.Data {
		ts, err := parseMetaTimestamp(r.Timestamp)
		if err != nil {
			return Page[TaggedMedia]{}, fmt.Errorf("instagram: decode tagged media %q timestamp: %w", r.ID, err)
		}
		items = append(items, TaggedMedia{
			ID:               r.ID,
			Caption:          r.Caption,
			MediaType:        r.MediaType,
			MediaProductType: r.MediaProductType,
			Permalink:        r.Permalink,
			Timestamp:        ts,
			MediaURL:         r.MediaURL,
			Username:         r.Username,
			LikeCount:        r.LikeCount,
			CommentsCount:    r.CommentsCount,
		})
	}
	after := ""
	if resp.Paging != nil && resp.Paging.Next != "" && resp.Paging.Cursors != nil {
		after = strings.TrimSpace(resp.Paging.Cursors.After)
	}
	return Page[TaggedMedia]{Items: items, After: after}, nil
}

// GetMentionedMedia fetches media where the IG account was @mentioned via
// GET /{v}/{ig}?fields=mentioned_media.media_id({mediaID}){...} (FR-208).
func (c *HTTPClient) GetMentionedMedia(ctx context.Context, igUserID, mediaID string) (MentionedMedia, error) {
	mid, err := validateGraphExpansionID("media_id", mediaID)
	if err != nil {
		return MentionedMedia{}, err
	}
	q := url.Values{}
	q.Set("fields", fmt.Sprintf("mentioned_media.media_id(%s){%s}", mid, mentionedMediaSubFields))

	var resp struct {
		MentionedMedia *rawTaggedMediaItem `json:"mentioned_media,omitempty"`
	}
	if err := c.graph.Get(ctx, c.resolveUserSegment(igUserID), c.token, q, &resp); err != nil {
		return MentionedMedia{}, mapIGScopeError(err, c.commentsScopeName())
	}
	if resp.MentionedMedia == nil || strings.TrimSpace(resp.MentionedMedia.ID) == "" {
		return MentionedMedia{}, errs.New(errs.CodeNotFound, fmt.Sprintf("mentioned media %q not found", mid))
	}
	r := resp.MentionedMedia
	ts, err := parseMetaTimestamp(r.Timestamp)
	if err != nil {
		return MentionedMedia{}, fmt.Errorf("instagram: decode mentioned_media %q timestamp: %w", r.ID, err)
	}
	return MentionedMedia{
		ID:               r.ID,
		Caption:          r.Caption,
		MediaType:        r.MediaType,
		MediaProductType: r.MediaProductType,
		Permalink:        r.Permalink,
		Timestamp:        ts,
		MediaURL:         r.MediaURL,
		Username:         r.Username,
		LikeCount:        r.LikeCount,
		CommentsCount:    r.CommentsCount,
	}, nil
}

// GetMentionedComment fetches a comment where the IG account was @mentioned via
// GET /{v}/{ig}?fields=mentioned_comment.comment_id({commentID}){...} (FR-208).
func (c *HTTPClient) GetMentionedComment(ctx context.Context, igUserID, commentID string) (MentionedComment, error) {
	cid, err := validateGraphExpansionID("comment_id", commentID)
	if err != nil {
		return MentionedComment{}, err
	}
	q := url.Values{}
	q.Set("fields", fmt.Sprintf("mentioned_comment.comment_id(%s){%s}", cid, mentionedCommentSubFields))

	var resp struct {
		MentionedComment *struct {
			ID        string `json:"id"`
			Text      string `json:"text,omitempty"`
			Timestamp string `json:"timestamp,omitempty"`
			Username  string `json:"username,omitempty"`
			LikeCount *int   `json:"like_count,omitempty"`
			Media     *struct {
				ID        string `json:"id"`
				MediaType string `json:"media_type,omitempty"`
				Permalink string `json:"permalink,omitempty"`
				Caption   string `json:"caption,omitempty"`
				Timestamp string `json:"timestamp,omitempty"`
			} `json:"media,omitempty"`
		} `json:"mentioned_comment,omitempty"`
	}
	if err := c.graph.Get(ctx, c.resolveUserSegment(igUserID), c.token, q, &resp); err != nil {
		return MentionedComment{}, mapIGScopeError(err, c.commentsScopeName())
	}
	if resp.MentionedComment == nil || strings.TrimSpace(resp.MentionedComment.ID) == "" {
		return MentionedComment{}, errs.New(errs.CodeNotFound, fmt.Sprintf("mentioned comment %q not found", cid))
	}
	mc := resp.MentionedComment
	ts, err := parseMetaTimestamp(mc.Timestamp)
	if err != nil {
		return MentionedComment{}, fmt.Errorf("instagram: decode mentioned_comment %q timestamp: %w", mc.ID, err)
	}
	out := MentionedComment{
		ID:        mc.ID,
		Text:      mc.Text,
		Username:  mc.Username,
		Timestamp: ts,
		LikeCount: mc.LikeCount,
	}
	if mc.Media != nil && strings.TrimSpace(mc.Media.ID) != "" {
		mts, err := parseMetaTimestamp(mc.Media.Timestamp)
		if err != nil {
			return MentionedComment{}, fmt.Errorf("instagram: decode mentioned_comment media %q timestamp: %w", mc.Media.ID, err)
		}
		out.Media = &MentionedCommentMedia{
			ID:        mc.Media.ID,
			MediaType: mc.Media.MediaType,
			Permalink: mc.Media.Permalink,
			Caption:   mc.Media.Caption,
			Timestamp: mts,
		}
	}
	return out, nil
}
