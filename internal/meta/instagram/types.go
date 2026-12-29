package instagram

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Default field sets requested from the Instagram Graph API.
var (
	MeFields = []string{
		"id", "username", "name", "account_type",
		"followers_count", "media_count", "profile_picture_url",
	}
	MediaFields = []string{
		"id", "media_type", "media_product_type", "caption", "permalink",
		"timestamp", "media_url", "thumbnail_url", "children{id}",
	}
	CommentFields = []string{
		"id", "text", "username", "timestamp", "like_count", "hidden", "replies{id}",
	}
	CommentGetFields = []string{
		"id", "text", "username", "timestamp", "like_count", "hidden",
	}
)

// Me is the response of GET /{v}/me or GET /{v}/{ig-user-id}.
type Me struct {
	ID                string `json:"id"`
	Username          string `json:"username"`
	Name              string `json:"name,omitempty"`
	AccountType       string `json:"account_type,omitempty"`
	FollowersCount    int    `json:"followers_count"`
	MediaCount        int    `json:"media_count"`
	ProfilePictureURL string `json:"profile_picture_url,omitempty"`
}

// AccountRef identifies an Instagram account discovered via assigned_instagram_accounts
// (unified) or linked Facebook Pages (fb_login_page).
type AccountRef struct {
	ID          string `json:"id"`
	Username    string `json:"username,omitempty"`
	Name        string `json:"name,omitempty"`
	AccountType string `json:"account_type,omitempty"`
	PageID      string `json:"page_id,omitempty"`
	PageName    string `json:"page_name,omitempty"`
}

// Media is one Instagram media item returned by GET /{v}/{ig-user-id}/media.
type Media struct {
	ID               string
	MediaType        string
	MediaProductType string
	Caption          string
	Permalink        string
	MediaURL         string
	ThumbnailURL     string
	Timestamp        time.Time
	ChildrenCount    int
}

// Page is a cursor-paginated slice of items. After is populated only when Meta
// indicates another page exists (paging.next is present), and never contains
// Meta's raw paging.next URL.
type Page[T any] struct {
	Items []T
	After string
}

// TokenDebug is the data payload of GET /{v}/debug_token.
type TokenDebug struct {
	AppID               string   `json:"app_id,omitempty"`
	Type                string   `json:"type,omitempty"`
	IsValid             bool     `json:"is_valid"`
	UserID              string   `json:"user_id"`
	ExpiresAt           int64    `json:"expires_at"`
	DataAccessExpiresAt int64    `json:"data_access_expires_at,omitempty"`
	Scopes              []string `json:"scopes,omitempty"`
}

// ExchangeCodeRequest configures OAuth code exchange.
type ExchangeCodeRequest struct {
	ClientID     string
	ClientSecret string
	GrantType    string // defaults to "authorization_code"
	RedirectURI  string
	Code         string
}

// LongLivedToken is the response of token exchange or refresh endpoints.
type LongLivedToken struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int64  `json:"expires_in"`
}

// PublishingLimit is the decoded response of GET /{v}/{ig-user-id}/content_publishing_limit.
type PublishingLimit struct {
	Total     int
	Window    time.Duration
	Used      int
	FetchedAt time.Time
}

// TrialParams specifies Trial Reels graduation_strategy for POST /{v}/{ig-user-id}/media (STORY-21-01).
type TrialParams struct {
	GraduationStrategy string `json:"graduation_strategy"`
}

// UserTag specifies a user tag serialized as JSON on POST /{v}/{ig-user-id}/media (STORY-21-01).
type UserTag struct {
	Username string  `json:"username"`
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
}

// ContainerSpec specifies the form parameters for POST /{v}/{ig-user-id}/media
// (STORY-16-06, STORY-16-07, STORY-21-01).
type ContainerSpec struct {
	MediaType                string
	ImageURL                 string
	VideoURL                 string
	Caption                  string
	AltText                  string
	CoverURL                 string
	IsCarouselItem           bool
	Children                 []string
	ShareToFeed              *bool
	TrialParams              *TrialParams
	Collaborators            []string
	UserTags                 []UserTag
	LocationID               string
	ThumbOffset              *int
	IsAIGenerated            bool
	IsPaidPartnership        bool
	BrandedContentSponsorIDs []string
}

// ContainerStatus is the Meta container processing status_code returned by
// GET /{v}/{container-id}?fields=status_code,status.
type ContainerStatus string

const (
	ContainerStatusInProgress ContainerStatus = "IN_PROGRESS"
	ContainerStatusFinished   ContainerStatus = "FINISHED"
	ContainerStatusError      ContainerStatus = "ERROR"
	ContainerStatusExpired    ContainerStatus = "EXPIRED"
	ContainerStatusPublished  ContainerStatus = "PUBLISHED"
)

type rawPublishingLimitResp struct {
	Data []struct {
		QuotaUsage int `json:"quota_usage"`
		Config     *struct {
			QuotaTotal    int `json:"quota_total"`
			QuotaDuration int `json:"quota_duration"`
		} `json:"config,omitempty"`
	} `json:"data"`
}

// DecodePublishingLimit decodes a raw content_publishing_limit JSON body and rejects
// missing config or non-positive quota_total / quota_duration values.
func DecodePublishingLimit(body []byte) (PublishingLimit, error) {
	var resp rawPublishingLimitResp
	if err := json.Unmarshal(body, &resp); err != nil {
		return PublishingLimit{}, fmt.Errorf("instagram: decode publishing limit: %w", err)
	}
	if len(resp.Data) == 0 {
		return PublishingLimit{}, fmt.Errorf("instagram: publishing limit response missing data")
	}
	row := resp.Data[0]
	if row.Config == nil {
		return PublishingLimit{}, fmt.Errorf("instagram: publishing limit response missing config")
	}
	if row.Config.QuotaTotal <= 0 {
		return PublishingLimit{}, fmt.Errorf("instagram: publishing limit quota_total must be > 0, got %d", row.Config.QuotaTotal)
	}
	if row.Config.QuotaDuration <= 0 {
		return PublishingLimit{}, fmt.Errorf("instagram: publishing limit quota_duration must be > 0, got %d", row.Config.QuotaDuration)
	}
	if row.QuotaUsage < 0 {
		return PublishingLimit{}, fmt.Errorf("instagram: publishing limit quota_usage must be >= 0, got %d", row.QuotaUsage)
	}
	return PublishingLimit{
		Total:  row.Config.QuotaTotal,
		Window: time.Duration(row.Config.QuotaDuration) * time.Second,
		Used:   row.QuotaUsage,
	}, nil
}

type rawMediaItem struct {
	ID               string `json:"id"`
	MediaType        string `json:"media_type"`
	MediaProductType string `json:"media_product_type,omitempty"`
	Caption          string `json:"caption,omitempty"`
	Permalink        string `json:"permalink,omitempty"`
	MediaURL         string `json:"media_url,omitempty"`
	ThumbnailURL     string `json:"thumbnail_url,omitempty"`
	Timestamp        string `json:"timestamp,omitempty"`
	Children         *struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data,omitempty"`
	} `json:"children,omitempty"`
}

type rawPaging struct {
	Cursors *struct {
		Before string `json:"before,omitempty"`
		After  string `json:"after,omitempty"`
	} `json:"cursors,omitempty"`
	Next string `json:"next,omitempty"`
}

type rawMediaList struct {
	Data   []rawMediaItem `json:"data"`
	Paging *rawPaging     `json:"paging,omitempty"`
}

// DecodeMedia decodes a raw Instagram media list JSON response into Page[Media].
// A missing media_url (e.g., reels with protected audio) is decoded cleanly as "".
func DecodeMedia(raw []byte) (Page[Media], error) {
	var resp rawMediaList
	if err := json.Unmarshal(raw, &resp); err != nil {
		return Page[Media]{}, fmt.Errorf("instagram: decode media list: %w", err)
	}
	items := make([]Media, 0, len(resp.Data))
	for _, r := range resp.Data {
		ts, err := parseMetaTimestamp(r.Timestamp)
		if err != nil {
			return Page[Media]{}, fmt.Errorf("instagram: decode media %q timestamp: %w", r.ID, err)
		}
		childrenCount := 0
		if r.Children != nil {
			childrenCount = len(r.Children.Data)
		}
		items = append(items, Media{
			ID:               r.ID,
			MediaType:        r.MediaType,
			MediaProductType: r.MediaProductType,
			Caption:          r.Caption,
			Permalink:        r.Permalink,
			MediaURL:         r.MediaURL,
			ThumbnailURL:     r.ThumbnailURL,
			Timestamp:        ts,
			ChildrenCount:    childrenCount,
		})
	}
	after := ""
	if resp.Paging != nil && resp.Paging.Next != "" && resp.Paging.Cursors != nil {
		after = resp.Paging.Cursors.After
	}
	return Page[Media]{
		Items: items,
		After: after,
	}, nil
}

func parseMetaTimestamp(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, nil
	}
	for _, layout := range []string{
		"2006-01-02T15:04:05-0700",
		time.RFC3339Nano,
		time.RFC3339,
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized timestamp %q", s)
}

// Comment is one Instagram comment or reply (STORY-17-02, STORY-17-03).
type Comment struct {
	ID         string
	Text       string
	Username   string
	Timestamp  time.Time
	LikeCount  int
	Hidden     bool
	ReplyCount int
}

// CommentsPage is a cursor-paginated page of Instagram comments.
type CommentsPage = Page[Comment]

type rawCommentItem struct {
	ID        string `json:"id"`
	Text      string `json:"text"`
	Username  string `json:"username"`
	Timestamp string `json:"timestamp"`
	LikeCount int    `json:"like_count"`
	Hidden    bool   `json:"hidden"`
	Replies   *struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data,omitempty"`
	} `json:"replies,omitempty"`
}

type rawCommentList struct {
	Data   []rawCommentItem `json:"data"`
	Paging *rawPaging       `json:"paging,omitempty"`
}

func decodeRawComment(r rawCommentItem) (Comment, error) {
	ts, err := parseMetaTimestamp(r.Timestamp)
	if err != nil {
		return Comment{}, fmt.Errorf("instagram: decode comment %q timestamp: %w", r.ID, err)
	}
	replyCount := 0
	if r.Replies != nil {
		replyCount = len(r.Replies.Data)
	}
	return Comment{
		ID:         r.ID,
		Text:       r.Text,
		Username:   r.Username,
		Timestamp:  ts,
		LikeCount:  r.LikeCount,
		Hidden:     r.Hidden,
		ReplyCount: replyCount,
	}, nil
}

// DecodeComments decodes a raw Instagram comments list JSON response into CommentsPage.
func DecodeComments(raw []byte) (CommentsPage, error) {
	var resp rawCommentList
	if err := json.Unmarshal(raw, &resp); err != nil {
		return CommentsPage{}, fmt.Errorf("instagram: decode comments list: %w", err)
	}
	items := make([]Comment, 0, len(resp.Data))
	for _, r := range resp.Data {
		cm, err := decodeRawComment(r)
		if err != nil {
			return CommentsPage{}, err
		}
		items = append(items, cm)
	}
	after := ""
	if resp.Paging != nil && resp.Paging.Next != "" && resp.Paging.Cursors != nil {
		after = resp.Paging.Cursors.After
	}
	return CommentsPage{
		Items: items,
		After: after,
	}, nil
}

// DecodeComment decodes a single Instagram comment JSON object.
func DecodeComment(raw []byte) (Comment, error) {
	var item rawCommentItem
	if err := json.Unmarshal(raw, &item); err != nil {
		return Comment{}, fmt.Errorf("instagram: decode comment: %w", err)
	}
	return decodeRawComment(item)
}
