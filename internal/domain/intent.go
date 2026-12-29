package domain

// Intent is the closed sum type of parsed write operation intents.
// Only types declared in package domain can implement it (enforced by isIntent).
//
//sumtype:decl
type Intent interface {
	isIntent()
	Kind() Kind
}

// MediaKind classifies the media shape of a post or individual media item.
type MediaKind string

const (
	MediaKindText     MediaKind = "text"
	MediaKindImage    MediaKind = "image"
	MediaKindVideo    MediaKind = "video"
	MediaKindCarousel MediaKind = "carousel"
)

// MediaRef identifies a single staged or remote media item attached to a post.
type MediaRef struct {
	StagedID string    `json:"staged_id,omitempty"`
	URL      string    `json:"url,omitempty"`
	Kind     MediaKind `json:"kind,omitempty"`
	AltText  string    `json:"alt_text,omitempty"`
	SHA256   string    `json:"sha256,omitempty"`
}

// ReplyControl restricts who can reply to a published post.
type ReplyControl string

const (
	ReplyControlEveryone             ReplyControl = "everyone"
	ReplyControlAccountsYouFollow    ReplyControl = "accounts_you_follow"
	ReplyControlMentionedOnly        ReplyControl = "mentioned_only"
	ReplyControlParentPostAuthorOnly ReplyControl = "parent_post_author_only"
	ReplyControlFollowersOnly        ReplyControl = "followers_only"
)

// PollSpec describes a Threads poll attachment.
type PollSpec struct {
	Options         []string `json:"options"`
	DurationSeconds int      `json:"duration_seconds,omitempty"`
}

// GIFRef identifies an external GIF attachment.
type GIFRef struct {
	Provider string `json:"provider"`
	ID       string `json:"id"`
}

// TextSpoiler marks a spoiler range in post text.
type TextSpoiler struct {
	Offset int `json:"offset"`
	Length int `json:"length"`
}

// TextStyling marks a styled range inside a TextAttachment.
type TextStyling struct {
	Offset int    `json:"offset"`
	Length int    `json:"length"`
	Style  string `json:"style"`
}

// TextAttachment holds a long-form text attachment (up to 10 000 chars).
type TextAttachment struct {
	Plaintext string        `json:"plaintext"`
	LinkURL   string        `json:"link_url,omitempty"`
	Styling   []TextStyling `json:"styling,omitempty"`
}

// PostIntent is the parsed intent for threads_post (both standard posts and quotes).
type PostIntent struct {
	Text                 string          `json:"text,omitempty"`
	Media                []MediaRef      `json:"media,omitempty"`
	MediaKind            MediaKind       `json:"media_kind,omitempty"`
	LinkAttachment       string          `json:"link_attachment,omitempty"`
	QuotePostID          string          `json:"quote_post_id,omitempty"`
	ReplyTo              string          `json:"reply_to,omitempty"`
	AltText              string          `json:"alt_text,omitempty"`
	ReplyControl         ReplyControl    `json:"reply_control,omitempty"`
	TopicTag             string          `json:"topic_tag,omitempty"`
	Poll                 *PollSpec       `json:"poll,omitempty"`
	GIF                  *GIFRef         `json:"gif,omitempty"`
	Ghost                bool            `json:"ghost,omitempty"`
	SpoilerMedia         bool            `json:"spoiler_media,omitempty"`
	TextSpoilers         []TextSpoiler   `json:"text_spoilers,omitempty"`
	TextAttachment       *TextAttachment `json:"text_attachment,omitempty"`
	IsMadeWithAI             bool            `json:"is_made_with_ai,omitempty"`
	LocationID               string          `json:"location_id,omitempty"`
	EnableReplyApprovals     bool            `json:"enable_reply_approvals,omitempty"`
	CrossreshareToIG         bool            `json:"crossreshare_to_ig,omitempty"`
	CrossreshareToIGDarkMode bool            `json:"crossreshare_to_ig_dark_mode,omitempty"`
	AllowlistedCountryCodes  []string        `json:"allowlisted_country_codes,omitempty"`
	Account                  string          `json:"account,omitempty"`
	DryRun                   bool            `json:"dry_run,omitempty"`
}

func (PostIntent) isIntent() {}

// Kind returns KindQuote when QuotePostID is set, otherwise KindPost.
func (p PostIntent) Kind() Kind {
	if p.QuotePostID != "" {
		return KindQuote
	}
	return KindPost
}

// ReplyIntent is the parsed intent for threads_reply.
type ReplyIntent struct {
	ReplyTo              string          `json:"reply_to"`
	Text                 string          `json:"text,omitempty"`
	Media                []MediaRef      `json:"media,omitempty"`
	MediaKind            MediaKind       `json:"media_kind,omitempty"`
	LinkAttachment       string          `json:"link_attachment,omitempty"`
	AltText              string          `json:"alt_text,omitempty"`
	ReplyControl         ReplyControl    `json:"reply_control,omitempty"`
	TopicTag             string          `json:"topic_tag,omitempty"`
	Poll                 *PollSpec       `json:"poll,omitempty"`
	GIF                  *GIFRef         `json:"gif,omitempty"`
	SpoilerMedia         bool            `json:"spoiler_media,omitempty"`
	TextSpoilers         []TextSpoiler   `json:"text_spoilers,omitempty"`
	TextAttachment       *TextAttachment `json:"text_attachment,omitempty"`
	IsMadeWithAI         bool            `json:"is_made_with_ai,omitempty"`
	LocationID           string          `json:"location_id,omitempty"`
	EnableReplyApprovals bool            `json:"enable_reply_approvals,omitempty"`
	Account              string          `json:"account,omitempty"`
	DryRun               bool            `json:"dry_run,omitempty"`
}

func (ReplyIntent) isIntent() {}

// Kind returns KindReply.
func (ReplyIntent) Kind() Kind { return KindReply }

// RepostIntent is the parsed intent for threads_repost.
type RepostIntent struct {
	PostID  string `json:"post_id"`
	Account string `json:"account,omitempty"`
	DryRun  bool   `json:"dry_run,omitempty"`
}

func (RepostIntent) isIntent() {}

// Kind returns KindRepost.
func (RepostIntent) Kind() Kind { return KindRepost }

// ChainIntent is the parsed intent for threads_post_chain.
type ChainIntent struct {
	Links   []PostIntent `json:"links"`
	Account string       `json:"account,omitempty"`
	DryRun  bool         `json:"dry_run,omitempty"`
}

func (ChainIntent) isIntent() {}

// Kind returns KindChain.
func (ChainIntent) Kind() Kind { return KindChain }

// DisconnectIntent is the parsed intent for accounts_disconnect.
type DisconnectIntent struct {
	Account   string `json:"account,omitempty"`
	AccountID string `json:"account_id,omitempty"`
}

func (DisconnectIntent) isIntent() {}

// Kind returns KindDisconnect.
func (DisconnectIntent) Kind() Kind { return KindDisconnect }

// HideReplyIntent is the parsed intent for threads_hide_reply (STORY-10-01).
type HideReplyIntent struct {
	ReplyID string `json:"reply_id"`
	Account string `json:"account,omitempty"`
}

func (HideReplyIntent) isIntent() {}

// Kind returns KindHideReply.
func (HideReplyIntent) Kind() Kind { return KindHideReply }

// UnhideReplyIntent is the parsed intent for threads_unhide_reply (STORY-10-01).
type UnhideReplyIntent struct {
	ReplyID string `json:"reply_id"`
	Account string `json:"account,omitempty"`
}

func (UnhideReplyIntent) isIntent() {}

// Kind returns KindUnhideReply.
func (UnhideReplyIntent) Kind() Kind { return KindUnhideReply }

// DeletePostIntent is the parsed intent for threads_delete_post (STORY-10-02).
type DeletePostIntent struct {
	PostID  string `json:"post_id"`
	Account string `json:"account,omitempty"`
}

func (DeletePostIntent) isIntent() {}

// Kind returns KindDeletePost.
func (DeletePostIntent) Kind() Kind { return KindDeletePost }

// ReviewReplyIntent is the parsed intent for threads_review_pending_reply (STORY-10-03).
type ReviewReplyIntent struct {
	ReplyID string `json:"reply_id"`
	Action  string `json:"action"`
	Account string `json:"account,omitempty"`
}

func (ReviewReplyIntent) isIntent() {}

// Kind returns KindReviewReply.
func (ReviewReplyIntent) Kind() Kind { return KindReviewReply }
