package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	toolCodeInstruction = "ask the human for the code shown on the server console"
)

// RequestCodeResult is the agent-facing response after issuing a local tool_code.
// It deliberately never includes the confirmation code itself (STORY-05-07 AC2).
type RequestCodeResult struct {
	OpID        string       `json:"op_id"`
	Phase       domain.Phase `json:"phase"`
	Channel     string       `json:"channel"`
	Instruction string       `json:"instruction"`
}

// KindClass maps a domain.Kind to its confirmation safety class.
// Unknown kinds fail closed as ClassDestructive.
func KindClass(kind domain.Kind) confirm.Class {
	switch kind {
	case domain.KindPost,
		domain.KindReply,
		domain.KindQuote,
		domain.KindChain,
		domain.KindRepost,
		domain.KindHideReply,
		domain.KindUnhideReply,
		domain.KindReviewReply,
		domain.KindIGPublish,
		domain.KindIGCommentReply,
		domain.KindIGCommentHide,
		domain.KindIGDMSend,
		domain.KindIGPrivateReply,
		domain.KindIGToggleComments,
		domain.KindIGCollabRespond,
		domain.KindIGDMSetProfile,
		domain.KindIGBatchCommentActions,
		domain.KindThreadsBatchReplyActions:
		return confirm.ClassWrite
	case domain.KindDeletePost, domain.KindDisconnect, domain.KindIGCommentDelete, domain.KindIGDeleteMedia:
		return confirm.ClassDestructive
	default:
		return confirm.ClassDestructive
	}
}

// OperationClass resolves the effective confirmation class for op, including dynamic
// destructive escalation for ig_batch_comment_actions containing any delete sub-op.
func OperationClass(op domain.Operation) confirm.Class {
	kind := domain.Kind(op.Kind)
	if kind == domain.KindIGBatchCommentActions {
		var intent domain.IGBatchCommentActionsIntent
		if err := json.Unmarshal([]byte(op.IntentJSON), &intent); err != nil {
			// Fail closed if intent cannot be parsed.
			return confirm.ClassDestructive
		}
		if intent.HasDestructive() {
			return confirm.ClassDestructive
		}
		return confirm.ClassWrite
	}
	return KindClass(kind)
}

// RequestCode issues a single-use tool_code for a PREPARED write operation in local mode
// (with confirm.tool_code=true) and delivers the code strictly via the configured Notifier.
// Destructive operations are always denied with reason destructive_requires_human.
func (s *Service) RequestCode(ctx context.Context, principal, opID string, mode confirm.Mode, toolCodeEnabled bool) (RequestCodeResult, error) {
	if s == nil || s.db == nil || s.codes == nil || s.notifier == nil {
		return RequestCodeResult{}, errs.New(errs.CodeInternal, "tool_code confirmation is not configured")
	}
	if opID == "" {
		return RequestCodeResult{}, errs.InvalidArgument("op_id", "operation id is required")
	}

	op, err := s.loadOpForPrincipal(ctx, principal, opID)
	if err != nil {
		return RequestCodeResult{}, err
	}

	if OperationClass(op) == confirm.ClassDestructive {
		return RequestCodeResult{}, destructiveToolCodeDenied()
	}
	if mode != confirm.ModeLocal || !toolCodeEnabled {
		return RequestCodeResult{}, errs.New(
			errs.CodeConfirmationDenied,
			"tool_code confirmation requires local mode with confirm.tool_code=true",
			errs.WithDetails{"reason": "tool_code_disabled"},
		)
	}
	if op.Phase != domain.PREPARED {
		return RequestCodeResult{}, errs.New(
			errs.CodeConflict,
			fmt.Sprintf("operation %s is in phase %s and cannot issue a confirmation code", op.ID, op.Phase),
			errs.WithDetails{"phase": string(op.Phase)},
		)
	}

	code, err := s.codes.Issue(ctx, opMetaFromOperation(op))
	if err != nil {
		return RequestCodeResult{}, err
	}
	if err := s.notifier.Notify(ctx, domain.Notification{
		Kind:    NotificationKindHumanCode,
		OpID:    op.ID,
		Message: code,
	}); err != nil {
		return RequestCodeResult{}, fmt.Errorf("ops: notify human confirmation code for %s: %w", op.ID, err)
	}

	return RequestCodeResult{
		OpID:        op.ID,
		Phase:       op.Phase,
		Channel:     string(confirm.ChannelToolCode),
		Instruction: toolCodeInstruction,
	}, nil
}

// ConfirmWithCode verifies code via confirm.Codes and approves the operation through Service.Approve
// (re-checking payload digest I2 and CAS PREPARED -> APPROVED).
// Destructive operations and non-local or disabled tool_code configurations are denied.
func (s *Service) ConfirmWithCode(ctx context.Context, principal, opID, code string, mode confirm.Mode, toolCodeEnabled bool) (domain.Operation, error) {
	if s == nil || s.db == nil || s.codes == nil {
		return domain.Operation{}, errs.New(errs.CodeInternal, "tool_code confirmation is not configured")
	}
	if opID == "" {
		return domain.Operation{}, errs.InvalidArgument("op_id", "operation id is required")
	}

	op, err := s.loadOpForPrincipal(ctx, principal, opID)
	if err != nil {
		return domain.Operation{}, err
	}

	if OperationClass(op) == confirm.ClassDestructive {
		return domain.Operation{}, destructiveToolCodeDenied()
	}
	if mode != confirm.ModeLocal || !toolCodeEnabled {
		return domain.Operation{}, errs.New(
			errs.CodeConfirmationDenied,
			"tool_code confirmation requires local mode with confirm.tool_code=true",
			errs.WithDetails{"reason": "tool_code_disabled"},
		)
	}

	approval, err := s.codes.Verify(ctx, opMetaFromOperation(op), code)
	if err != nil {
		return domain.Operation{}, err
	}
	return s.Approve(ctx, approval)
}

func (s *Service) loadOpForPrincipal(ctx context.Context, principal, opID string) (domain.Operation, error) {
	op, err := s.db.Operations().Get(ctx, opID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return domain.Operation{}, errs.New(errs.CodeNotFound, fmt.Sprintf("operation %q not found", opID))
		}
		return domain.Operation{}, fmt.Errorf("ops: load operation %s: %w", opID, err)
	}
	if op.PrincipalID != principal {
		return domain.Operation{}, errs.New(errs.CodeNotFound, fmt.Sprintf("operation %q not found", opID))
	}
	return op, nil
}

func opMetaFromOperation(op domain.Operation) confirm.OpMeta {
	return confirm.OpMeta{
		ID:        op.ID,
		Digest:    op.PayloadDigest,
		Principal: op.PrincipalID,
		Preview:   op.PreviewText,
		ExpiresAt: op.ExpiresAt,
	}
}

func destructiveToolCodeDenied() *errs.Error {
	return errs.New(
		errs.CodeConfirmationDenied,
		"destructive_requires_human",
		errs.WithDetails{"reason": "destructive_requires_human"},
		errs.WithHint("destructive operations require human confirmation via an MCP client with MRTR or elicitation form support"),
	)
}
