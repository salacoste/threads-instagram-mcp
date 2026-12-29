package domain

// IGPrivateReply is the parsed intent for ig_private_reply (STORY-23-01).
type IGPrivateReply struct {
	AccountID AccountID `json:"account_id,omitempty"`
	CommentID string    `json:"comment_id"`
	Text      string    `json:"text"`
}

func (IGPrivateReply) isIntent() {}

// Kind returns KindIGPrivateReply.
func (IGPrivateReply) Kind() Kind { return KindIGPrivateReply }

// Digest returns the canonical SHA-256 digest of i.
func (i IGPrivateReply) Digest() [32]byte {
	sum, err := payloadDigestBytes(i)
	if err != nil {
		return [32]byte{}
	}
	return sum
}

// IGToggleComments is the parsed intent for ig_toggle_comments (STORY-23-02).
type IGToggleComments struct {
	AccountID      AccountID `json:"account_id,omitempty"`
	MediaID        string    `json:"media_id"`
	CommentEnabled bool      `json:"comment_enabled"`
}

func (IGToggleComments) isIntent() {}

// Kind returns KindIGToggleComments.
func (IGToggleComments) Kind() Kind { return KindIGToggleComments }

// Digest returns the canonical SHA-256 digest of i.
func (i IGToggleComments) Digest() [32]byte {
	sum, err := payloadDigestBytes(i)
	if err != nil {
		return [32]byte{}
	}
	return sum
}

// IGDeleteMedia is the parsed intent for ig_delete_media (STORY-23-02).
type IGDeleteMedia struct {
	AccountID AccountID `json:"account_id,omitempty"`
	MediaID   string    `json:"media_id"`
}

func (IGDeleteMedia) isIntent() {}

// Kind returns KindIGDeleteMedia.
func (IGDeleteMedia) Kind() Kind { return KindIGDeleteMedia }

// Digest returns the canonical SHA-256 digest of i.
func (i IGDeleteMedia) Digest() [32]byte {
	sum, err := payloadDigestBytes(i)
	if err != nil {
		return [32]byte{}
	}
	return sum
}

// IGCollabRespond is the parsed intent for ig_respond_collab_invite (STORY-23-03).
type IGCollabRespond struct {
	AccountID AccountID `json:"account_id,omitempty"`
	MediaID   string    `json:"media_id"`
	Accept    bool      `json:"accept"`
}

func (IGCollabRespond) isIntent() {}

// Kind returns KindIGCollabRespond.
func (IGCollabRespond) Kind() Kind { return KindIGCollabRespond }

// Digest returns the canonical SHA-256 digest of i.
func (i IGCollabRespond) Digest() [32]byte {
	sum, err := payloadDigestBytes(i)
	if err != nil {
		return [32]byte{}
	}
	return sum
}
