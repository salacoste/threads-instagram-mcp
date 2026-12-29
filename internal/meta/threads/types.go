// Package threads implements the Threads Graph API client seam on top of
// internal/meta/graph (STORY-04-01..04-06).
package threads

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
)

// Default field sets requested from the Threads Graph API.
var (
	ProfileFields = []string{
		"id", "username", "name", "threads_biography",
		"threads_profile_picture_url", "is_verified",
	}
	DefaultPostFields = []string{
		"id", "media_product_type", "media_type", "media_url", "permalink",
		"owner", "username", "text", "timestamp", "shortcode", "thumbnail_url",
		"children", "is_quote_post", "has_replies", "topic_tag",
	}
	DefaultReplyFields = []string{
		"id", "text", "username", "topic_tag", "timestamp", "media_product_type",
		"media_type", "permalink", "shortcode", "has_replies", "root_post",
		"replied_to", "is_reply", "hide_status",
	}
	DefaultSearchFields = []string{
		"id", "text", "media_type", "permalink", "timestamp", "username",
		"has_replies", "is_quote_post", "is_reply",
	}
	DefaultPendingReplyFields = []string{
		"id", "text", "username", "timestamp", "media_product_type",
		"media_type", "permalink", "shortcode", "root_post",
		"replied_to", "is_reply", "reply_approval_status",
	}
	PublicProfileFields = []string{
		"username", "name", "profile_picture_url", "biography",
		"is_verified", "follower_count", "likes_count", "quotes_count",
		"replies_count", "reposts_count", "views_count",
	}
	DefaultLocationFields = []string{
		"id", "name", "address", "city", "country", "latitude", "longitude", "postal_code",
	}
)

// IDRef is a nested object reference such as owner, root_post, or replied_to.
type IDRef struct {
	ID string `json:"id"`
}

// Profile is the response of GET /me.
type Profile struct {
	ID                string `json:"id"`
	Username          string `json:"username"`
	Name              string `json:"name,omitempty"`
	ProfilePictureURL string `json:"threads_profile_picture_url,omitempty"`
	Biography         string `json:"threads_biography,omitempty"`
	IsVerified        bool   `json:"is_verified"`
}

// PublicProfile is the response of GET /profile_lookup (FR-210).
type PublicProfile struct {
	Username          string `json:"username"`
	Name              string `json:"name,omitempty"`
	ProfilePictureURL string `json:"profile_picture_url,omitempty"`
	Biography         string `json:"biography,omitempty"`
	IsVerified        bool   `json:"is_verified"`
	FollowerCount     int    `json:"follower_count,omitempty"`
	LikesCount        int    `json:"likes_count,omitempty"`
	QuotesCount       int    `json:"quotes_count,omitempty"`
	RepliesCount      int    `json:"replies_count,omitempty"`
	RepostsCount      int    `json:"reposts_count,omitempty"`
	ViewsCount        int    `json:"views_count,omitempty"`
}

// Location is one Threads location returned by GET /location_search or GET /{location_id} (FR-211).
type Location struct {
	ID         string   `json:"id"`
	Name       string   `json:"name,omitempty"`
	Address    string   `json:"address,omitempty"`
	City       string   `json:"city,omitempty"`
	Country    string   `json:"country,omitempty"`
	Latitude   *float64 `json:"latitude,omitempty"`
	Longitude  *float64 `json:"longitude,omitempty"`
	PostalCode string   `json:"postal_code,omitempty"`
}

// Post is one Threads media item returned by list, get, mentions, or search endpoints.
type Post struct {
	ID                string        `json:"id"`
	MediaProductType  string        `json:"media_product_type,omitempty"`
	MediaType         string        `json:"media_type,omitempty"`
	MediaURL          string        `json:"media_url,omitempty"`
	Permalink         string        `json:"permalink,omitempty"`
	Owner             *IDRef        `json:"owner,omitempty"`
	Username          string        `json:"username,omitempty"`
	Text              string        `json:"text,omitempty"`
	Timestamp         string        `json:"timestamp,omitempty"`
	Shortcode         string        `json:"shortcode,omitempty"`
	ThumbnailURL      string        `json:"thumbnail_url,omitempty"`
	Children          *ChildrenEdge `json:"children,omitempty"`
	IsQuotePost       bool          `json:"is_quote_post,omitempty"`
	QuotedPost        *IDRef        `json:"quoted_post,omitempty"`
	RepostedPost      *IDRef        `json:"reposted_post,omitempty"`
	AltText           string        `json:"alt_text,omitempty"`
	LinkAttachmentURL string        `json:"link_attachment_url,omitempty"`
	HasReplies        bool          `json:"has_replies,omitempty"`
	ReplyAudience     string        `json:"reply_audience,omitempty"`
	TopicTag          string        `json:"topic_tag,omitempty"`
	IsReply           bool          `json:"is_reply,omitempty"`
	HideStatus        string        `json:"hide_status,omitempty"`
	RootPost          *IDRef        `json:"root_post,omitempty"`
	RepliedTo         *IDRef        `json:"replied_to,omitempty"`
}

// ChildrenEdge wraps child media references on carousel posts.
type ChildrenEdge struct {
	Data []IDRef `json:"data,omitempty"`
}

// PostPage is a cursor-paginated list of posts.
type PostPage struct {
	Posts      []Post
	NextCursor string
}

// Reply is one item returned by /{post-id}/replies or /{post-id}/conversation.
type Reply struct {
	ID               string `json:"id"`
	Text             string `json:"text,omitempty"`
	Username         string `json:"username,omitempty"`
	TopicTag         string `json:"topic_tag,omitempty"`
	Timestamp        string `json:"timestamp,omitempty"`
	MediaProductType string `json:"media_product_type,omitempty"`
	MediaType        string `json:"media_type,omitempty"`
	Permalink        string `json:"permalink,omitempty"`
	Shortcode        string `json:"shortcode,omitempty"`
	HasReplies       bool   `json:"has_replies,omitempty"`
	IsReply          bool   `json:"is_reply,omitempty"`
	HideStatus       string `json:"hide_status,omitempty"`
	RootPost         *IDRef `json:"root_post,omitempty"`
	RepliedTo        *IDRef `json:"replied_to,omitempty"`
}

// ReplyPage is a cursor-paginated list of replies.
type ReplyPage struct {
	Replies    []Reply
	NextCursor string
}

// PendingReply is one item returned by GET /{post-id}/pending_replies (STORY-10-03).
type PendingReply struct {
	ID                  string `json:"id"`
	Text                string `json:"text,omitempty"`
	Username            string `json:"username,omitempty"`
	Timestamp           string `json:"timestamp,omitempty"`
	MediaProductType    string `json:"media_product_type,omitempty"`
	MediaType           string `json:"media_type,omitempty"`
	Permalink           string `json:"permalink,omitempty"`
	Shortcode           string `json:"shortcode,omitempty"`
	IsReply             bool   `json:"is_reply,omitempty"`
	ReplyApprovalStatus string `json:"reply_approval_status,omitempty"`
	RootPost            *IDRef `json:"root_post,omitempty"`
	RepliedTo           *IDRef `json:"replied_to,omitempty"`
}

// PendingReplyPage is a cursor-paginated list of pending replies.
type PendingReplyPage struct {
	Replies    []PendingReply
	NextCursor string
}

// PageOptions configures cursor pagination for list endpoints.
type PageOptions struct {
	Limit  int
	Cursor string
	Fields []string
	Status string // optional status filter (e.g. approval_status for pending_replies)
}

// ListPostsOptions configures GET /{user}/threads.
type ListPostsOptions struct {
	Limit  int
	Cursor string
	Since  time.Time
	Until  time.Time
	Fields []string
}

// SearchOptions configures GET /keyword_search.
type SearchOptions struct {
	Query          string
	SearchType     string // TOP | RECENT
	SearchMode     string // KEYWORD | TAG
	MediaType      string // TEXT | IMAGE | VIDEO
	Since          time.Time
	Until          time.Time
	AuthorUsername string
	Limit          int
	Cursor         string
	Fields         []string
}

// InsightValue is one value entry inside an InsightMetric.
type InsightValue struct {
	Value any `json:"value"`
}

// InsightMetric is one metric entry returned by media or user insights endpoints.
type InsightMetric struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Period      string         `json:"period,omitempty"`
	Title       string         `json:"title,omitempty"`
	Description string         `json:"description,omitempty"`
	Values      []InsightValue `json:"values,omitempty"`
	TotalValue  *InsightValue  `json:"total_value,omitempty"`
}

// IntValue returns the numeric metric value when present in TotalValue or Values[0].
func (m InsightMetric) IntValue() (int, bool) {
	if m.TotalValue != nil {
		if v, ok := anyToInt(m.TotalValue.Value); ok {
			return v, true
		}
	}
	if len(m.Values) > 0 {
		if v, ok := anyToInt(m.Values[0].Value); ok {
			return v, true
		}
	}
	return 0, false
}

func anyToInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil
	default:
		return 0, false
	}
}

// UserInsightsOptions configures GET /{user}/threads_insights.
type UserInsightsOptions struct {
	Metrics   []string
	Breakdown string // country | city | age | gender
	Since     time.Time
	Until     time.Time
}

// CreateContainerRequest configures POST /{user}/threads.
type CreateContainerRequest struct {
	MediaType            string // TEXT | IMAGE | VIDEO | CAROUSEL
	Text                 string
	ImageURL             string
	VideoURL             string
	AltText              string
	IsCarouselItem       bool
	Children             []string
	ReplyToID            string
	QuotePostID          string
	LinkAttachment       string
	ReplyControl         string
	TopicTag             string
	Poll                 *domain.PollSpec
	GIF                  *domain.GIFRef
	PollAttachment       *PollAttachment
	GIFAttachment        *GIFAttachment
	Ghost                bool
	SpoilerMedia         bool
	TextSpoilers         []domain.TextSpoiler
	TextAttachment       *domain.TextAttachment
	IsMadeWithAI             bool
	LocationID               string
	EnableReplyApprovals     bool
	CrossreshareToIG         bool
	CrossreshareToIGDarkMode bool
	AllowlistedCountryCodes  []string
}

// ContainerStatusResult is the response of GET /{container-id}.
type ContainerStatusResult struct {
	ID           string `json:"id"`
	Status       string `json:"status"`
	ErrorMessage string `json:"error_message,omitempty"`
}

// DeleteResult is the response of DELETE /{post-id}.
type DeleteResult struct {
	Success   bool   `json:"success"`
	DeletedID string `json:"deleted_id"`
}

// TokenDebug is the data payload of GET /debug_token.
type TokenDebug struct {
	AppID               string   `json:"app_id,omitempty"`
	Type                string   `json:"type,omitempty"`
	IsValid             bool     `json:"is_valid"`
	UserID              string   `json:"user_id"`
	ExpiresAt           int64    `json:"expires_at"`
	DataAccessExpiresAt int64    `json:"data_access_expires_at,omitempty"`
	Scopes              []string `json:"scopes,omitempty"`
}

// ExchangeCodeRequest configures POST /oauth/access_token.
type ExchangeCodeRequest struct {
	ClientID     string
	ClientSecret string
	GrantType    string // defaults to "authorization_code"
	RedirectURI  string
	Code         string
}

// FlexID decodes a Meta identifier that may be encoded as a JSON string or integer.
type FlexID string

// UnmarshalJSON accepts either a JSON string or a JSON number.
func (f *FlexID) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "" || s == "null" {
		*f = ""
		return nil
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		var str string
		if err := json.Unmarshal(b, &str); err != nil {
			return err
		}
		*f = FlexID(str)
		return nil
	}
	var num json.Number
	if err := json.Unmarshal(b, &num); err == nil {
		*f = FlexID(num.String())
		return nil
	}
	var i int64
	if err := json.Unmarshal(b, &i); err != nil {
		return err
	}
	*f = FlexID(strconv.FormatInt(i, 10))
	return nil
}

// ShortLivedToken is the response of POST /oauth/access_token.
type ShortLivedToken struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	UserID      FlexID `json:"user_id"`
}

// LongLivedToken is the response of GET /access_token and GET /refresh_access_token.
type LongLivedToken struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int64  `json:"expires_in"`
}

type paging struct {
	Cursors *struct {
		Before string `json:"before,omitempty"`
		After  string `json:"after,omitempty"`
	} `json:"cursors,omitempty"`
}

func (p *paging) nextCursor() string {
	if p == nil || p.Cursors == nil {
		return ""
	}
	return p.Cursors.After
}
