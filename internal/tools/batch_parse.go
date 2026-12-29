package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

const (
	// MinBatchActions is the minimum number of actions in a batch moderation request.
	MinBatchActions = 1
	// MaxBatchActions is the maximum number of actions in a batch moderation request.
	MaxBatchActions = 50
)

type igBatchRawInput struct {
	Account string                        `json:"account"`
	Actions []domain.IGBatchCommentAction `json:"actions"`
	DryRun  bool                          `json:"dry_run"`
}

type threadsBatchRawInput struct {
	Account string                           `json:"account"`
	Actions []domain.ThreadsBatchReplyAction `json:"actions"`
	DryRun  bool                             `json:"dry_run"`
}

// ParseIGBatchCommentActions validates raw arguments for ig_batch_comment_actions
// and returns a normalized domain.IGBatchCommentActionsIntent.
func ParseIGBatchCommentActions(raw map[string]any) (domain.IGBatchCommentActionsIntent, error) {
	if len(raw) == 0 {
		return domain.IGBatchCommentActionsIntent{}, errs.InvalidArgument("actions", "actions must contain between 1 and 50 items")
	}

	b, err := json.Marshal(raw)
	if err != nil {
		return domain.IGBatchCommentActionsIntent{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_batch_comment_actions arguments: %v", err))
	}

	var in igBatchRawInput
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return domain.IGBatchCommentActionsIntent{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_batch_comment_actions arguments: %v", err))
	}

	if len(in.Actions) < MinBatchActions || len(in.Actions) > MaxBatchActions {
		return domain.IGBatchCommentActionsIntent{}, errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("actions must contain between %d and %d items", MinBatchActions, MaxBatchActions),
			errs.WithDetails{
				"field":  "actions",
				"min":    MinBatchActions,
				"max":    MaxBatchActions,
				"actual": len(in.Actions),
			},
		)
	}

	actions := make([]domain.IGBatchCommentAction, len(in.Actions))
	for i, a := range in.Actions {
		op := strings.ToLower(strings.TrimSpace(a.Op))
		commentID := strings.TrimSpace(a.CommentID)
		mediaID := strings.TrimSpace(a.MediaID)
		text := a.Text
		fieldPrefix := fmt.Sprintf("actions[%d]", i)

		switch op {
		case domain.IGBatchOpReply:
			if commentID == "" {
				return domain.IGBatchCommentActionsIntent{}, errs.InvalidArgument(fieldPrefix+".comment_id", "comment_id is required for reply")
			}
			if err := validateIGCommentText(fieldPrefix+".text", text); err != nil {
				return domain.IGBatchCommentActionsIntent{}, err
			}
		case domain.IGBatchOpComment:
			if mediaID == "" {
				return domain.IGBatchCommentActionsIntent{}, errs.InvalidArgument(fieldPrefix+".media_id", "media_id is required for comment")
			}
			if err := validateIGCommentText(fieldPrefix+".text", text); err != nil {
				return domain.IGBatchCommentActionsIntent{}, err
			}
		case domain.IGBatchOpHide, domain.IGBatchOpUnhide, domain.IGBatchOpDelete:
			if commentID == "" {
				return domain.IGBatchCommentActionsIntent{}, errs.InvalidArgument(fieldPrefix+".comment_id", fmt.Sprintf("comment_id is required for %s", op))
			}
		case domain.IGBatchOpPrivateReply:
			if commentID == "" {
				return domain.IGBatchCommentActionsIntent{}, errs.InvalidArgument(fieldPrefix+".comment_id", "comment_id is required for private_reply")
			}
			if strings.TrimSpace(text) == "" {
				return domain.IGBatchCommentActionsIntent{}, errs.InvalidArgument(fieldPrefix+".text", "text must not be empty for private_reply")
			}
			if n := len(text); n > MaxIGPrivateReplyBytes {
				return domain.IGBatchCommentActionsIntent{}, errs.New(
					errs.CodeInvalidArgument,
					fmt.Sprintf("private_reply text exceeds %d UTF-8 bytes", MaxIGPrivateReplyBytes),
					errs.WithDetails{
						"field":  fieldPrefix + ".text",
						"limit":  MaxIGPrivateReplyBytes,
						"actual": n,
					},
				)
			}
		default:
			return domain.IGBatchCommentActionsIntent{}, errs.InvalidArgument(
				fieldPrefix+".op",
				fmt.Sprintf("unsupported ig batch op %q (must be reply, comment, hide, unhide, delete, or private_reply)", a.Op),
			)
		}

		actions[i] = domain.IGBatchCommentAction{
			Op:        op,
			CommentID: commentID,
			MediaID:   mediaID,
			Text:      text,
		}
	}

	return domain.IGBatchCommentActionsIntent{
		Account: strings.TrimSpace(in.Account),
		Actions: actions,
		DryRun:  in.DryRun,
	}, nil
}

func validateIGCommentText(field, text string) error {
	if strings.TrimSpace(text) == "" {
		return errs.InvalidArgument(field, "text must not be empty")
	}
	if n := utf8.RuneCountInString(text); n > MaxIGCommentReplyLen {
		return errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("text exceeds %d runes", MaxIGCommentReplyLen),
			errs.WithDetails{
				"field":  field,
				"limit":  MaxIGCommentReplyLen,
				"actual": n,
			},
		)
	}
	return nil
}

// ParseThreadsBatchReplyActions validates raw arguments for threads_batch_reply_actions
// and returns a normalized domain.ThreadsBatchReplyActionsIntent.
func ParseThreadsBatchReplyActions(raw map[string]any) (domain.ThreadsBatchReplyActionsIntent, error) {
	if len(raw) == 0 {
		return domain.ThreadsBatchReplyActionsIntent{}, errs.InvalidArgument("actions", "actions must contain between 1 and 50 items")
	}

	b, err := json.Marshal(raw)
	if err != nil {
		return domain.ThreadsBatchReplyActionsIntent{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid threads_batch_reply_actions arguments: %v", err))
	}

	var in threadsBatchRawInput
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return domain.ThreadsBatchReplyActionsIntent{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid threads_batch_reply_actions arguments: %v", err))
	}

	if len(in.Actions) < MinBatchActions || len(in.Actions) > MaxBatchActions {
		return domain.ThreadsBatchReplyActionsIntent{}, errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("actions must contain between %d and %d items", MinBatchActions, MaxBatchActions),
			errs.WithDetails{
				"field":  "actions",
				"min":    MinBatchActions,
				"max":    MaxBatchActions,
				"actual": len(in.Actions),
			},
		)
	}

	actions := make([]domain.ThreadsBatchReplyAction, len(in.Actions))
	for i, a := range in.Actions {
		op := strings.ToLower(strings.TrimSpace(a.Op))
		replyID := strings.TrimSpace(a.ReplyID)
		postID := strings.TrimSpace(a.PostID)
		text := a.Text
		fieldPrefix := fmt.Sprintf("actions[%d]", i)

		switch op {
		case domain.ThreadsBatchOpReply:
			if postID == "" && replyID == "" {
				return domain.ThreadsBatchReplyActionsIntent{}, errs.InvalidArgument(fieldPrefix+".post_id", "post_id or reply_id is required for reply")
			}
			if strings.TrimSpace(text) == "" {
				return domain.ThreadsBatchReplyActionsIntent{}, errs.InvalidArgument(fieldPrefix+".text", "text must not be empty for reply")
			}
			if n := TextLen(text); n > MaxPostTextLen {
				return domain.ThreadsBatchReplyActionsIntent{}, errs.New(
					errs.CodeInvalidArgument,
					fmt.Sprintf("reply text exceeds %d characters", MaxPostTextLen),
					errs.WithDetails{
						"field":  fieldPrefix + ".text",
						"limit":  MaxPostTextLen,
						"actual": n,
					},
				)
			}
		case domain.ThreadsBatchOpHide,
			domain.ThreadsBatchOpUnhide,
			domain.ThreadsBatchOpApprovePending,
			domain.ThreadsBatchOpIgnorePending:
			if replyID == "" {
				return domain.ThreadsBatchReplyActionsIntent{}, errs.InvalidArgument(fieldPrefix+".reply_id", fmt.Sprintf("reply_id is required for %s", op))
			}
		default:
			return domain.ThreadsBatchReplyActionsIntent{}, errs.InvalidArgument(
				fieldPrefix+".op",
				fmt.Sprintf("unsupported threads batch op %q (must be reply, hide, unhide, approve_pending, or ignore_pending)", a.Op),
			)
		}

		actions[i] = domain.ThreadsBatchReplyAction{
			Op:      op,
			ReplyID: replyID,
			PostID:  postID,
			Text:    text,
		}
	}

	return domain.ThreadsBatchReplyActionsIntent{
		Account: strings.TrimSpace(in.Account),
		Actions: actions,
		DryRun:  in.DryRun,
	}, nil
}

// SubOpToPolicyAction maps a batch sub-operation to its canonical single-action tool name
// so policy.disabled_actions is enforced per sub-op.
func SubOpToPolicyAction(platform, op string) string {
	p := strings.ToLower(strings.TrimSpace(platform))
	o := strings.ToLower(strings.TrimSpace(op))

	switch p {
	case "ig", "instagram":
		switch o {
		case domain.IGBatchOpDelete:
			return "ig_delete_comment"
		case domain.IGBatchOpHide, domain.IGBatchOpUnhide:
			return "ig_hide_comment"
		case domain.IGBatchOpReply, domain.IGBatchOpComment:
			return "ig_reply_comment"
		case domain.IGBatchOpPrivateReply:
			return "ig_private_reply"
		default:
			return ""
		}
	case "threads":
		switch o {
		case domain.ThreadsBatchOpReply:
			return "threads_reply"
		case domain.ThreadsBatchOpHide:
			return "threads_hide_reply"
		case domain.ThreadsBatchOpUnhide:
			return "threads_unhide_reply"
		case domain.ThreadsBatchOpApprovePending, domain.ThreadsBatchOpIgnorePending:
			return "threads_review_pending_reply"
		default:
			return ""
		}
	default:
		return ""
	}
}
