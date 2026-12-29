package domain

// KindIGDMSetProfile identifies an ig_dm_set_profile write operation (STORY-30-01).
const KindIGDMSetProfile Kind = "ig_dm_set_profile"

// IGDMIceBreaker configures one Instagram DM ice breaker question/payload pair (STORY-30-01).
type IGDMIceBreaker struct {
	Question string `json:"question"`
	Payload  string `json:"payload"`
}

// IGDMPersistentMenuItem configures one Instagram DM persistent menu button (STORY-30-01).
// Type must be "postback" (requiring Payload) or "web_url" (requiring an https:// URL).
type IGDMPersistentMenuItem struct {
	Type    string `json:"type"`
	Title   string `json:"title"`
	Payload string `json:"payload,omitempty"`
	URL     string `json:"url,omitempty"`
}

// IGDMSetProfileIntent is the parsed intent for ig_dm_set_profile (STORY-30-01).
type IGDMSetProfileIntent struct {
	AccountID      AccountID                `json:"account_id,omitempty"`
	Account        string                   `json:"account,omitempty"`
	IceBreakers    []IGDMIceBreaker         `json:"ice_breakers,omitempty"`
	PersistentMenu []IGDMPersistentMenuItem `json:"persistent_menu,omitempty"`
	Clear          []string                 `json:"clear,omitempty"`
	DryRun         bool                     `json:"-"`
}

func (IGDMSetProfileIntent) isIntent() {}

// Kind returns KindIGDMSetProfile.
func (IGDMSetProfileIntent) Kind() Kind { return KindIGDMSetProfile }

// Digest returns the canonical SHA-256 digest bytes of i.
func (i IGDMSetProfileIntent) Digest() [32]byte {
	sum, err := payloadDigestBytes(i)
	if err != nil {
		return [32]byte{}
	}
	return sum
}

// PayloadDigest returns the canonical lowercase hex SHA-256 digest of i.
func (i IGDMSetProfileIntent) PayloadDigest() (string, error) {
	return PayloadDigest(i)
}

// IGDMQuickReply represents a quick reply button attached to an Instagram DM (STORY-30-01).
type IGDMQuickReply struct {
	Title   string `json:"title"`
	Payload string `json:"payload"`
}

// IGDMReaction represents a react or unreact action on an existing Instagram DM (STORY-30-01).
type IGDMReaction struct {
	Action string `json:"action"` // "react" | "unreact"
	MID    string `json:"mid"`
	Emoji  string `json:"emoji,omitempty"`
}

// IGDMMediaAttachment represents an image, video, or audio attachment sent via Instagram DM (STORY-30-01).
type IGDMMediaAttachment struct {
	Type string `json:"type"` // "image" | "video" | "audio"
	URL  string `json:"url"`
}

// IGDMRichSendIntent extends IGDMSend with quick replies, reply-to MID, reactions,
// and media attachments (STORY-30-01).
type IGDMRichSendIntent struct {
	AccountID       AccountID            `json:"account_id,omitempty"`
	ThreadID        string               `json:"thread_id,omitempty"`
	RecipientIGSID  string               `json:"recipient_igsid"`
	Text            string               `json:"text,omitempty"`
	HumanAgent      bool                 `json:"human_agent,omitempty"`
	QuickReplies    []IGDMQuickReply     `json:"quick_replies,omitempty"`
	ReplyToMID      string               `json:"reply_to_mid,omitempty"`
	Reaction        *IGDMReaction        `json:"reaction,omitempty"`
	MediaAttachment *IGDMMediaAttachment `json:"media_attachment,omitempty"`
	DryRun          bool                 `json:"-"`
}

func (IGDMRichSendIntent) isIntent() {}

// Kind returns KindIGDMSend.
func (IGDMRichSendIntent) Kind() Kind { return KindIGDMSend }

// HasRichFields reports whether any rich DM extension field is populated.
func (i IGDMRichSendIntent) HasRichFields() bool {
	return len(i.QuickReplies) > 0 ||
		i.ReplyToMID != "" ||
		i.Reaction != nil ||
		i.MediaAttachment != nil
}

// ToBase converts i to a plain IGDMSend intent.
func (i IGDMRichSendIntent) ToBase() IGDMSend {
	return IGDMSend{
		AccountID:      i.AccountID,
		ThreadID:       i.ThreadID,
		RecipientIGSID: i.RecipientIGSID,
		Text:           i.Text,
		HumanAgent:     i.HumanAgent,
	}
}

// Digest returns the canonical SHA-256 digest bytes of i covering all rich fields.
func (i IGDMRichSendIntent) Digest() [32]byte {
	sum, err := payloadDigestBytes(i)
	if err != nil {
		return [32]byte{}
	}
	return sum
}

// PayloadDigest returns the canonical lowercase hex SHA-256 digest of i.
func (i IGDMRichSendIntent) PayloadDigest() (string, error) {
	return PayloadDigest(i)
}
