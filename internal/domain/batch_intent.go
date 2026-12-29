package domain

import "strings"

const (
	// KindIGBatchCommentActions is the operation kind for ig_batch_comment_actions (STORY-27-02).
	KindIGBatchCommentActions Kind = "ig_batch_comment_actions"
	// KindThreadsBatchReplyActions is the operation kind for threads_batch_reply_actions (STORY-27-03).
	KindThreadsBatchReplyActions Kind = "threads_batch_reply_actions"
)

// Batch item outcome statuses.
const (
	BatchStatusSucceeded = "succeeded"
	BatchStatusFailed    = "failed"
	BatchStatusUnknown   = "unknown"
)

// Instagram batch comment action op values.
const (
	IGBatchOpReply        = "reply"
	IGBatchOpComment      = "comment"
	IGBatchOpHide         = "hide"
	IGBatchOpUnhide       = "unhide"
	IGBatchOpDelete       = "delete"
	IGBatchOpPrivateReply = "private_reply"
)

// Threads batch reply action op values.
const (
	ThreadsBatchOpReply          = "reply"
	ThreadsBatchOpHide           = "hide"
	ThreadsBatchOpUnhide         = "unhide"
	ThreadsBatchOpApprovePending = "approve_pending"
	ThreadsBatchOpIgnorePending  = "ignore_pending"
)

// IGBatchCommentAction is one action inside an ig_batch_comment_actions intent.
type IGBatchCommentAction struct {
	Op        string `json:"op"`
	CommentID string `json:"comment_id,omitempty"`
	MediaID   string `json:"media_id,omitempty"`
	Text      string `json:"text,omitempty"`
}

// IGBatchCommentActionsIntent is the parsed intent for ig_batch_comment_actions (STORY-27-02).
type IGBatchCommentActionsIntent struct {
	Account string                 `json:"account,omitempty"`
	Actions []IGBatchCommentAction `json:"actions"`
	DryRun  bool                   `json:"-"`
}

func (IGBatchCommentActionsIntent) isIntent() {}

// Kind returns KindIGBatchCommentActions.
func (IGBatchCommentActionsIntent) Kind() Kind { return KindIGBatchCommentActions }

// PayloadDigest returns the canonical lowercase hex SHA-256 digest of i.
func (i IGBatchCommentActionsIntent) PayloadDigest() (string, error) {
	return PayloadDigest(i)
}

// Digest returns the canonical SHA-256 digest bytes of i.
func (i IGBatchCommentActionsIntent) Digest() [32]byte {
	sum, err := payloadDigestBytes(i)
	if err != nil {
		return [32]byte{}
	}
	return sum
}

// HasDestructive reports whether any action in the batch is a permanent delete.
func (i IGBatchCommentActionsIntent) HasDestructive() bool {
	for _, a := range i.Actions {
		if strings.EqualFold(strings.TrimSpace(a.Op), IGBatchOpDelete) {
			return true
		}
	}
	return false
}

// HasPrivateReply reports whether any action in the batch is a private_reply DM.
func (i IGBatchCommentActionsIntent) HasPrivateReply() bool {
	for _, a := range i.Actions {
		if strings.EqualFold(strings.TrimSpace(a.Op), IGBatchOpPrivateReply) {
			return true
		}
	}
	return false
}

// ThreadsBatchReplyAction is one action inside a threads_batch_reply_actions intent.
type ThreadsBatchReplyAction struct {
	Op      string `json:"op"`
	ReplyID string `json:"reply_id,omitempty"`
	PostID  string `json:"post_id,omitempty"`
	Text    string `json:"text,omitempty"`
}

// ThreadsBatchReplyActionsIntent is the parsed intent for threads_batch_reply_actions (STORY-27-03).
type ThreadsBatchReplyActionsIntent struct {
	Account string                    `json:"account,omitempty"`
	Actions []ThreadsBatchReplyAction `json:"actions"`
	DryRun  bool                      `json:"-"`
}

func (ThreadsBatchReplyActionsIntent) isIntent() {}

// Kind returns KindThreadsBatchReplyActions.
func (ThreadsBatchReplyActionsIntent) Kind() Kind { return KindThreadsBatchReplyActions }

// PayloadDigest returns the canonical lowercase hex SHA-256 digest of i.
func (i ThreadsBatchReplyActionsIntent) PayloadDigest() (string, error) {
	return PayloadDigest(i)
}

// Digest returns the canonical SHA-256 digest bytes of i.
func (i ThreadsBatchReplyActionsIntent) Digest() [32]byte {
	sum, err := payloadDigestBytes(i)
	if err != nil {
		return [32]byte{}
	}
	return sum
}

// BatchItemOutcome records the per-item result of a batch moderation operation.
type BatchItemOutcome struct {
	Index    int    `json:"index"`
	Op       string `json:"op"`
	TargetID string `json:"target_id"`
	Status   string `json:"status"` // succeeded | failed | unknown
	ResultID string `json:"result_id,omitempty"`
	Error    string `json:"error,omitempty"`
}
