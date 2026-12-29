// Package domain holds pure types shared across the server.
// It imports nothing under internal/ (architecture section 5, rule 1).
package domain

import "fmt"

// Phase is the lifecycle phase of an Operation (architecture section 9.2).
type Phase string

const (
	PREPARED          Phase = "PREPARED"
	APPROVED          Phase = "APPROVED"
	SCHEDULED         Phase = "SCHEDULED"
	CONTAINER_CREATED Phase = "CONTAINER_CREATED"
	CONTAINER_READY   Phase = "CONTAINER_READY"
	PUBLISHING        Phase = "PUBLISHING"
	PUBLISHED         Phase = "PUBLISHED"
	FAILED            Phase = "FAILED"
	CANCELLED         Phase = "CANCELLED"
	EXPIRED           Phase = "EXPIRED"
	OUTCOME_UNKNOWN   Phase = "OUTCOME_UNKNOWN"
	MISSED            Phase = "MISSED"
)

// String returns the phase name.
func (p Phase) String() string { return string(p) }

// AllPhases returns the 12 phases (11 from STORY-01-06 + MISSED from STORY-21-02).
func AllPhases() []Phase {
	return []Phase{
		PREPARED,
		APPROVED,
		SCHEDULED,
		CONTAINER_CREATED,
		CONTAINER_READY,
		PUBLISHING,
		PUBLISHED,
		FAILED,
		CANCELLED,
		EXPIRED,
		OUTCOME_UNKNOWN,
		MISSED,
	}
}

// ParsePhase parses a canonical uppercase phase name into a Phase.
func ParsePhase(s string) (Phase, error) {
	switch Phase(s) {
	case PREPARED,
		APPROVED,
		SCHEDULED,
		CONTAINER_CREATED,
		CONTAINER_READY,
		PUBLISHING,
		PUBLISHED,
		FAILED,
		CANCELLED,
		EXPIRED,
		OUTCOME_UNKNOWN,
		MISSED:
		return Phase(s), nil
	default:
		return "", fmt.Errorf("domain: unknown phase %q", s)
	}
}

// IsTerminal reports whether p is a terminal lifecycle phase.
func (p Phase) IsTerminal() bool {
	switch p {
	case PUBLISHED, FAILED, CANCELLED, EXPIRED, MISSED:
		return true
	case PREPARED, APPROVED, SCHEDULED, CONTAINER_CREATED, CONTAINER_READY, PUBLISHING, OUTCOME_UNKNOWN:
		return false
	default:
		return false
	}
}

// Transition identifies a directed (From, To) edge in the operation FSM.
type Transition struct {
	From Phase
	To   Phase
}

// Transitions is the literal 23-edge operation FSM transition table
// (19 from STORY-05-01 AC1 + SCHEDULED->MISSED from STORY-21-02 +
// SCHEDULED->CONTAINER_CREATED, CONTAINER_READY->MISSED, CONTAINER_READY->CANCELLED from STORY-29-04).
var Transitions = map[Transition]bool{
	{From: PREPARED, To: APPROVED}:  true,
	{From: PREPARED, To: CANCELLED}: true,
	{From: PREPARED, To: EXPIRED}:   true,

	{From: APPROVED, To: SCHEDULED}:         true,
	{From: APPROVED, To: CONTAINER_CREATED}: true,
	{From: APPROVED, To: PUBLISHING}:        true,
	{From: APPROVED, To: FAILED}:            true,
	{From: APPROVED, To: CANCELLED}:         true,

	{From: SCHEDULED, To: APPROVED}:          true,
	{From: SCHEDULED, To: CONTAINER_CREATED}: true,
	{From: SCHEDULED, To: CANCELLED}:         true,
	{From: SCHEDULED, To: MISSED}:            true,

	{From: CONTAINER_CREATED, To: CONTAINER_READY}: true,
	{From: CONTAINER_CREATED, To: FAILED}:          true,

	{From: CONTAINER_READY, To: PUBLISHING}: true,
	{From: CONTAINER_READY, To: CANCELLED}:  true,
	{From: CONTAINER_READY, To: MISSED}:     true,

	{From: PUBLISHING, To: PUBLISHED}:       true,
	{From: PUBLISHING, To: FAILED}:          true,
	{From: PUBLISHING, To: OUTCOME_UNKNOWN}: true,

	{From: OUTCOME_UNKNOWN, To: PUBLISHED}:       true,
	{From: OUTCOME_UNKNOWN, To: FAILED}:          true,
	{From: OUTCOME_UNKNOWN, To: OUTCOME_UNKNOWN}: true,
}

// CanTransition reports whether the base FSM allows transitioning from -> to.
func CanTransition(from, to Phase) bool {
	return Transitions[Transition{From: from, To: to}]
}

// Kind identifies the phase 1 operation kind.
type Kind string

const (
	KindPost        Kind = "post"
	KindReply       Kind = "reply"
	KindQuote       Kind = "quote"
	KindChain       Kind = "chain"
	KindRepost      Kind = "repost"
	KindHideReply   Kind = "hide_reply"
	KindUnhideReply Kind = "unhide_reply"
	KindDeletePost  Kind = "delete_post"
	KindReviewReply Kind = "review_reply"
	KindDisconnect      Kind = "disconnect"
	KindIGPublish       Kind = "ig_publish"
	KindIGCommentReply   Kind = "ig_comment_reply"
	KindIGCommentHide    Kind = "ig_comment_hide"
	KindIGCommentDelete  Kind = "ig_comment_delete"
	KindIGDMSend         Kind = "ig_dm_send"
	KindIGPrivateReply   Kind = "ig_private_reply"
	KindIGToggleComments Kind = "ig_toggle_comments"
	KindIGDeleteMedia    Kind = "ig_delete_media"
	KindIGCollabRespond  Kind = "ig_collab_respond"
)

// String returns the kind identifier.
func (k Kind) String() string { return string(k) }

// AllKinds returns all 10 phase 1 operation kinds.
func AllKinds() []Kind {
	return []Kind{
		KindPost,
		KindReply,
		KindQuote,
		KindChain,
		KindRepost,
		KindHideReply,
		KindUnhideReply,
		KindDeletePost,
		KindReviewReply,
		KindDisconnect,
	}
}

func (k Kind) isKnown() bool {
	switch k {
	case KindPost,
		KindReply,
		KindQuote,
		KindChain,
		KindRepost,
		KindHideReply,
		KindUnhideReply,
		KindDeletePost,
		KindReviewReply,
		KindDisconnect,
		KindIGPublish,
		KindIGCommentReply,
		KindIGCommentHide,
		KindIGCommentDelete,
		KindIGDMSend,
		KindIGPrivateReply,
		KindIGToggleComments,
		KindIGDeleteMedia,
		KindIGCollabRespond,
		KindIGDMSetProfile,
		KindIGBatchCommentActions,
		KindThreadsBatchReplyActions:
		return true
	default:
		return false
	}
}

// NeedsContainer reports whether k publishes via a Meta media container.
func (k Kind) NeedsContainer() bool {
	switch k {
	case KindPost, KindReply, KindQuote, KindChain, KindIGPublish:
		return true
	case KindRepost, KindHideReply, KindUnhideReply, KindDeletePost, KindReviewReply, KindDisconnect,
		KindIGCommentReply, KindIGCommentHide, KindIGCommentDelete, KindIGDMSend,
		KindIGPrivateReply, KindIGToggleComments, KindIGDeleteMedia, KindIGCollabRespond,
		KindIGDMSetProfile, KindIGBatchCommentActions, KindThreadsBatchReplyActions:
		return false
	default:
		return false
	}
}

// CanTransitionFor reports whether kind is allowed to transition from -> to.
// Services must call CanTransitionFor rather than CanTransition directly.
func CanTransitionFor(kind Kind, from, to Phase) bool {
	if !CanTransition(from, to) {
		return false
	}
	if from == APPROVED {
		if to == PUBLISHING {
			return kind.isKnown() && !kind.NeedsContainer()
		}
		if to == CONTAINER_CREATED {
			return kind.NeedsContainer()
		}
	}
	if from == SCHEDULED && to == CONTAINER_CREATED {
		return kind.NeedsContainer()
	}
	return true
}
