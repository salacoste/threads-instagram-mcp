package domain

import "time"

// IGKind identifies the Instagram media publication kind (STORY-16-06, STORY-16-07).
type IGKind string

const (
	IGKindImage    IGKind = "image"
	IGKindCarousel IGKind = "carousel"
	IGKindVideo    IGKind = "video"
	IGKindReel     IGKind = "reel"
	IGKindStory    IGKind = "story"
)

// IGTrialParams configures Instagram Trial Reels graduation strategy (STORY-21-01 / FR-201).
type IGTrialParams struct {
	GraduationStrategy string `json:"graduation_strategy"`
}

// IGUserTag tags a public Instagram user at normalized [0.0, 1.0] coordinates (STORY-21-01 / FR-201).
type IGUserTag struct {
	Username string  `json:"username"`
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
}

// IGAudioConfig configures a Reels audio track overlay on ig_publish (STORY-30-03).
type IGAudioConfig struct {
	AudioID     string `json:"audio_id"`
	AudioVolume *int   `json:"audio_volume,omitempty"`
	VideoVolume *int   `json:"video_volume,omitempty"`
}

// IGPostIntent is the parsed intent for ig_publish (STORY-16-06, STORY-16-07, STORY-21-01, STORY-21-02, STORY-30-03).
// IGKind uses the JSON tag "ig_kind" so canonical PayloadDigest can attach
// top-level "kind": "ig_publish" without colliding with the IG media kind.
type IGPostIntent struct {
	IGKind                   IGKind              `json:"ig_kind"`
	Caption                  string              `json:"caption,omitempty"`
	AltText                  string              `json:"alt_text,omitempty"`
	Items                    []MediaRef          `json:"items,omitempty"`
	ShareToFeed              *bool               `json:"share_to_feed,omitempty"`
	Cover                    *MediaRef           `json:"cover,omitempty"`
	Account                  string              `json:"account,omitempty"`
	TrialParams              *IGTrialParams      `json:"trial_params,omitempty"`
	Collaborators            []string            `json:"collaborators,omitempty"`
	UserTags                 []IGUserTag         `json:"user_tags,omitempty"`
	ItemAltTexts             map[int]string      `json:"item_alt_texts,omitempty"`
	ItemUserTags             map[int][]IGUserTag `json:"item_user_tags,omitempty"`
	LocationID               string              `json:"location_id,omitempty"`
	ThumbOffset              *int                `json:"thumb_offset,omitempty"`
	IsAIGenerated            bool                `json:"is_ai_generated,omitempty"`
	IsPaidPartnership        bool                `json:"is_paid_partnership,omitempty"`
	BrandedContentSponsorIDs []string            `json:"branded_content_sponsor_ids,omitempty"`
	AudioConfiguration       *IGAudioConfig      `json:"audio_configuration,omitempty"`
	FirstComment             string              `json:"first_comment,omitempty"`
	ScheduleAt               *time.Time          `json:"schedule_at,omitempty"`
	DryRun                   bool                `json:"-"`
}

func (IGPostIntent) isIntent() {}

// Kind returns KindIGPublish.
func (IGPostIntent) Kind() Kind { return KindIGPublish }

// Digest returns the canonical, order-sensitive SHA-256 digest of i covering
// ig_kind, caption, alt_text, share_to_feed, cover, account, and every item
// reference/hash in order.
func (i IGPostIntent) Digest() [32]byte {
	sum, err := payloadDigestBytes(i)
	if err != nil {
		return [32]byte{}
	}
	return sum
}

// IGCommentReply is the parsed intent for ig_reply_comment (STORY-17-02).
type IGCommentReply struct {
	AccountID AccountID `json:"account_id,omitempty"`
	CommentID string    `json:"comment_id"`
	Text      string    `json:"text"`
}

func (IGCommentReply) isIntent() {}

// Kind returns KindIGCommentReply.
func (IGCommentReply) Kind() Kind { return KindIGCommentReply }

// Digest returns the canonical SHA-256 digest of i.
func (i IGCommentReply) Digest() [32]byte {
	sum, err := payloadDigestBytes(i)
	if err != nil {
		return [32]byte{}
	}
	return sum
}

// IGCommentHide is the parsed intent for ig_hide_comment (STORY-17-03).
type IGCommentHide struct {
	AccountID AccountID `json:"account_id,omitempty"`
	CommentID string    `json:"comment_id"`
	Hide      bool      `json:"hide"`
}

func (IGCommentHide) isIntent() {}

// Kind returns KindIGCommentHide.
func (IGCommentHide) Kind() Kind { return KindIGCommentHide }

// Digest returns the canonical SHA-256 digest of i.
func (i IGCommentHide) Digest() [32]byte {
	sum, err := payloadDigestBytes(i)
	if err != nil {
		return [32]byte{}
	}
	return sum
}

// IGCommentDelete is the parsed intent for ig_delete_comment (STORY-17-03).
type IGCommentDelete struct {
	AccountID AccountID `json:"account_id,omitempty"`
	CommentID string    `json:"comment_id"`
}

func (IGCommentDelete) isIntent() {}

// Kind returns KindIGCommentDelete.
func (IGCommentDelete) Kind() Kind { return KindIGCommentDelete }

// Digest returns the canonical SHA-256 digest of i.
func (i IGCommentDelete) Digest() [32]byte {
	sum, err := payloadDigestBytes(i)
	if err != nil {
		return [32]byte{}
	}
	return sum
}

// IGDMSend is the parsed intent for ig_dm_send (STORY-20-05).
type IGDMSend struct {
	AccountID      AccountID `json:"account_id,omitempty"`
	ThreadID       string    `json:"thread_id,omitempty"`
	RecipientIGSID string    `json:"recipient_igsid"`
	Text           string    `json:"text"`
	HumanAgent     bool      `json:"human_agent,omitempty"`
}

func (IGDMSend) isIntent() {}

// Kind returns KindIGDMSend.
func (IGDMSend) Kind() Kind { return KindIGDMSend }

// Digest returns the canonical SHA-256 digest of i.
func (i IGDMSend) Digest() [32]byte {
	sum, err := payloadDigestBytes(i)
	if err != nil {
		return [32]byte{}
	}
	return sum
}
