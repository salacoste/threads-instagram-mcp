package publish

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

// BreakerChecker is the per-account write circuit breaker port satisfied by *quota.Breaker.
type BreakerChecker interface {
	Check(ctx context.Context, accountID string, bucket domain.Bucket) error
}

// IGMediaCommenter is an optional interface implemented by Instagram clients that
// support top-level POST /{media_id}/comments.
type IGMediaCommenter interface {
	CreateComment(ctx context.Context, mediaID, text string) (string, error)
}

// IGBatchConfirmClass returns confirm.ClassDestructive if ANY action in intent is
// a permanent delete, otherwise confirm.ClassWrite (STORY-27-02).
func IGBatchConfirmClass(intent domain.IGBatchCommentActionsIntent) confirm.Class {
	if intent.HasDestructive() {
		return confirm.ClassDestructive
	}
	return confirm.ClassWrite
}

// IGBatchPreflightOptions configures PreflightIGBatch.
type IGBatchPreflightOptions struct {
	AccountID        string
	IGDMEnabled      bool
	IsActionDisabled func(toolName string) bool
	Breaker          BreakerChecker
}

// IGBatchPreflightResult holds non-fatal warnings and inspected target comments from preflight.
type IGBatchPreflightResult struct {
	Warnings []string
	Targets  map[string]instagram.Comment
}

// PreflightIGBatch validates policy disabled_actions, --enable-ig-dm, write circuit breaker,
// 7-day private_reply window, and emits non-fatal state warnings (ALREADY_IN_STATE, COMMENT_HIDDEN)
// BEFORE confirmation.
func PreflightIGBatch(
	ctx context.Context,
	client instagram.Client,
	clk clock.Clock,
	intent domain.IGBatchCommentActionsIntent,
	opts IGBatchPreflightOptions,
) (IGBatchPreflightResult, error) {
	if clk == nil {
		clk = clock.Real{}
	}

	// 1. Check policy.disabled_actions per sub-op before confirmation.
	if opts.IsActionDisabled != nil {
		for i, act := range intent.Actions {
			toolName := tools.SubOpToPolicyAction("ig", act.Op)
			if toolName != "" && opts.IsActionDisabled(toolName) {
				return IGBatchPreflightResult{}, errs.New(
					errs.CodePolicyViolation,
					fmt.Sprintf("batch item %d (%s) is blocked by disabled_actions policy (%s)", i, act.Op, toolName),
					errs.WithDetails{
						"reason": "action_disabled",
						"action": toolName,
						"op":     act.Op,
						"index":  i,
					},
					errs.WithHint(fmt.Sprintf("Remove %s from policy.disabled_actions or remove %s items from the batch.", toolName, act.Op)),
				)
			}
		}
	}

	// 2. Fail fast when private_reply is requested without --enable-ig-dm.
	if intent.HasPrivateReply() && !opts.IGDMEnabled {
		return IGBatchPreflightResult{}, errs.New(
			errs.CodeUnavailable,
			"Instagram private_reply requires --enable-ig-dm to be enabled",
			errs.WithDetails{"reason": "ig_dm_disabled"},
			errs.WithHint("Start the server with --enable-ig-dm (ig_dm.enabled=true) before running private_reply actions."),
		)
	}

	// 3. Check per-account write circuit breaker before starting.
	if opts.Breaker != nil && opts.AccountID != "" {
		if err := opts.Breaker.Check(ctx, opts.AccountID, domain.BucketIGPosts); err != nil {
			return IGBatchPreflightResult{}, err
		}
	}

	res := IGBatchPreflightResult{
		Targets: make(map[string]instagram.Comment),
	}
	if client == nil {
		return res, nil
	}

	now := clk.Now().UTC()
	seen := make(map[string]bool)
	for i, act := range intent.Actions {
		cid := strings.TrimSpace(act.CommentID)
		if cid == "" {
			continue
		}
		cm, ok := res.Targets[cid]
		if !seen[cid] {
			seen[cid] = true
			fetched, err := client.GetComment(ctx, cid)
			if err == nil {
				cm = fetched
				res.Targets[cid] = cm
				ok = true
			}
		}
		if !ok {
			continue
		}

		switch act.Op {
		case domain.IGBatchOpPrivateReply:
			if err := CheckPrivateReplyWindow(cm.Timestamp, now); err != nil {
				return IGBatchPreflightResult{}, err
			}
			if cm.Hidden {
				res.Warnings = append(res.Warnings, fmt.Sprintf("COMMENT_HIDDEN: item %d target comment %s is currently hidden", i, cid))
			}
		case domain.IGBatchOpReply:
			if cm.Hidden {
				res.Warnings = append(res.Warnings, fmt.Sprintf("COMMENT_HIDDEN: item %d target comment %s is currently hidden", i, cid))
			}
		case domain.IGBatchOpHide:
			if cm.Hidden {
				res.Warnings = append(res.Warnings, fmt.Sprintf("ALREADY_IN_STATE: item %d target comment %s is already hidden", i, cid))
			}
		case domain.IGBatchOpUnhide:
			if !cm.Hidden {
				res.Warnings = append(res.Warnings, fmt.Sprintf("ALREADY_IN_STATE: item %d target comment %s is already visible", i, cid))
			}
		}
	}

	return res, nil
}

// IGBatchExecOptions configures ExecuteIGBatchCommentActions.
type IGBatchExecOptions struct {
	IGDMEnabled      bool
	IsActionDisabled func(toolName string) bool
	Breaker          BreakerChecker
	DMLimiter        *instagram.DMRateLimiter
}

// ParseBatchItemOutcomes decodes []domain.BatchItemOutcome stored in op.ContainerIDsJSON.
func ParseBatchItemOutcomes(op domain.Operation) ([]domain.BatchItemOutcome, error) {
	raw := strings.TrimSpace(op.ContainerIDsJSON)
	if raw == "" {
		return nil, nil
	}
	var outcomes []domain.BatchItemOutcome
	if err := json.Unmarshal([]byte(raw), &outcomes); err != nil {
		return nil, fmt.Errorf("publish: decode batch outcomes for %s: %w", op.ID, err)
	}
	return outcomes, nil
}

// SummarizeBatchOutcomes counts succeeded, failed, and unknown items in outcomes.
func SummarizeBatchOutcomes(outcomes []domain.BatchItemOutcome) (succeeded, failed, unknown int) {
	for _, o := range outcomes {
		switch o.Status {
		case domain.BatchStatusSucceeded:
			succeeded++
		case domain.BatchStatusFailed:
			failed++
		case domain.BatchStatusUnknown:
			unknown++
		}
	}
	return succeeded, failed, unknown
}

// ExecuteIGBatchCommentActions validates approval (Invariant I2) and executes an approved
// ig_batch_comment_actions operation sequentially with partial-failure isolation (STORY-27-02).
func (e *Executor) ExecuteIGBatchCommentActions(
	ctx context.Context,
	approval confirm.Approval,
	opts IGBatchExecOptions,
) (domain.Operation, []domain.BatchItemOutcome, error) {
	if e == nil || e.db == nil || e.clk == nil {
		return domain.Operation{}, nil, errs.New(errs.CodeInternal, "publish executor is not initialized")
	}
	if !approval.Valid() || approval.OpID() == "" || approval.Digest() == "" {
		return domain.Operation{}, nil, errs.New(errs.CodeConfirmationMismatch, "approval is invalid or empty")
	}

	op, err := e.db.Operations().Get(ctx, approval.OpID())
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return domain.Operation{}, nil, errs.New(errs.CodeConfirmationMismatch, "operation not found for approval")
		}
		return domain.Operation{}, nil, fmt.Errorf("publish: load operation %s: %w", approval.OpID(), err)
	}

	if approval.OpID() != op.ID || approval.Digest() != op.PayloadDigest || approval.Principal() != op.PrincipalID {
		return domain.Operation{}, nil, errs.New(errs.CodeConfirmationMismatch, "approval does not match operation digest or principal")
	}
	if op.Phase != domain.APPROVED {
		return domain.Operation{}, nil, errs.New(
			errs.CodeConflict,
			fmt.Sprintf("operation %s is in phase %s and cannot be executed", op.ID, op.Phase),
			errs.WithDetails{"phase": string(op.Phase)},
		)
	}
	if domain.Kind(op.Kind) != domain.KindIGBatchCommentActions {
		return domain.Operation{}, nil, errs.InvalidArgument("kind", fmt.Sprintf("expected %s, got %s", domain.KindIGBatchCommentActions, op.Kind))
	}

	var intent domain.IGBatchCommentActionsIntent
	if err := json.Unmarshal([]byte(op.IntentJSON), &intent); err != nil {
		return domain.Operation{}, nil, errs.New(errs.CodeInternal, fmt.Sprintf("publish: decode ig_batch_comment_actions intent: %v", err))
	}
	computedDigest, err := domain.PayloadDigest(intent)
	if err != nil || computedDigest != op.PayloadDigest {
		return domain.Operation{}, nil, errs.New(errs.CodeConfirmationMismatch, "operation intent digest mismatch")
	}

	// Re-check policy, --enable-ig-dm, and write circuit breaker before transitioning to PUBLISHING.
	if _, preErr := PreflightIGBatch(ctx, nil, e.clk, intent, IGBatchPreflightOptions{
		AccountID:        op.AccountID,
		IGDMEnabled:      opts.IGDMEnabled,
		IsActionDisabled: opts.IsActionDisabled,
		Breaker:          opts.Breaker,
	}); preErr != nil {
		failedOp, fErr := e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(preErr), preErr, "")
		return failedOp, nil, fErr
	}

	client, err := resolveIGClient(ctx, e.igFactory, e.accounts, op.AccountID)
	if err != nil {
		failedOp, fErr := e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(err), err, "")
		return failedOp, nil, fErr
	}

	dmBase := ""
	if intent.HasPrivateReply() {
		dmBase, err = resolveIGMetaUserID(ctx, e.accounts, op, client)
		if err != nil {
			failedOp, fErr := e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(err), err, "")
			return failedOp, nil, fErr
		}
	}

	// Invariant I3: persist PUBLISHING via CAS BEFORE calling Meta.
	if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
		domain.APPROVED, domain.PUBLISHING,
		store.OpPatch{},
		ops.EventDetail{},
	); err != nil {
		return domain.Operation{}, nil, err
	}

	outcomes := make([]domain.BatchItemOutcome, 0, len(intent.Actions))
	for i, act := range intent.Actions {
		outcome := e.executeIGBatchItem(ctx, op, client, dmBase, i, act, opts.DMLimiter)
		outcomes = append(outcomes, outcome)

		if e.auditHook != nil {
			detail := ops.EventDetail{
				MediaID: outcome.ResultID,
				Reason:  fmt.Sprintf("item=%d op=%s target=%s status=%s", i, act.Op, outcome.TargetID, outcome.Status),
			}
			if outcome.Error != "" {
				detail.ErrorCode = outcome.Status
			}
			_ = e.auditHook.RecordOpEvent(context.WithoutCancel(ctx), ops.AuditEvent{
				At:          e.clk.Now().UTC(),
				PrincipalID: op.PrincipalID,
				Actor:       ops.ActorSystem,
				Action:      "batch.ig." + act.Op,
				OpID:        op.ID,
				FromPhase:   domain.PUBLISHING,
				ToPhase:     domain.PUBLISHING,
				Detail:      detail,
			})
		}
	}

	finalOp, err := e.finalizeBatchOp(context.WithoutCancel(ctx), op, outcomes)
	return finalOp, outcomes, err
}

func (e *Executor) executeIGBatchItem(
	ctx context.Context,
	op domain.Operation,
	client instagram.Client,
	dmBase string,
	index int,
	act domain.IGBatchCommentAction,
	dmLimiter *instagram.DMRateLimiter,
) domain.BatchItemOutcome {
	targetID := act.CommentID
	if targetID == "" {
		targetID = act.MediaID
	}
	out := domain.BatchItemOutcome{
		Index:    index,
		Op:       act.Op,
		TargetID: targetID,
	}

	callCtx, cancel := withClockTimeout(ctx, e.clk, e.publishTimeout)
	defer cancel()

	var (
		resultID string
		callErr  error
	)

	switch act.Op {
	case domain.IGBatchOpReply:
		resultID, callErr = client.ReplyComment(callCtx, act.CommentID, act.Text)
	case domain.IGBatchOpComment:
		if commenter, ok := client.(IGMediaCommenter); ok {
			resultID, callErr = commenter.CreateComment(callCtx, act.MediaID, act.Text)
		} else {
			callErr = errs.New(errs.CodeUnavailable, "instagram client does not support top-level media comments (CreateComment)")
		}
	case domain.IGBatchOpHide:
		callErr = client.HideComment(callCtx, act.CommentID, true)
		if callErr == nil {
			resultID = act.CommentID
		}
	case domain.IGBatchOpUnhide:
		callErr = client.HideComment(callCtx, act.CommentID, false)
		if callErr == nil {
			resultID = act.CommentID
		}
	case domain.IGBatchOpDelete:
		callErr = client.DeleteComment(callCtx, act.CommentID)
		if callErr != nil {
			if de, ok := errs.As(callErr); ok && de.Code == errs.CodeNotFound {
				// Comment already absent -> treat as idempotent success.
				callErr = nil
			}
		}
		if callErr == nil {
			resultID = act.CommentID
		}
	case domain.IGBatchOpPrivateReply:
		eng, ok := client.(instagram.EngagementClient)
		if !ok {
			callErr = errs.New(errs.CodeInternal, "instagram client does not implement EngagementClient")
			break
		}
		if dmLimiter != nil {
			if waitErr := dmLimiter.Wait(callCtx, op.AccountID); waitErr != nil {
				callErr = waitErr
				break
			}
		}
		if cm, getErr := client.GetComment(callCtx, act.CommentID); getErr == nil {
			if winErr := CheckPrivateReplyWindow(cm.Timestamp, e.clk.Now()); winErr != nil {
				callErr = winErr
				break
			}
		}
		resultID, callErr = eng.SendPrivateReply(callCtx, dmBase, act.CommentID, act.Text)
	default:
		callErr = errs.InvalidArgument("op", fmt.Sprintf("unsupported ig batch op %q", act.Op))
	}

	if callErr != nil {
		observeUpstreamError(context.WithoutCancel(ctx), e.guard, op.AccountID, domain.KindIGPublish, callErr)
		if isUnknownOutcome(callErr, callCtx) {
			out.Status = domain.BatchStatusUnknown
		} else {
			out.Status = domain.BatchStatusFailed
		}
		out.Error = callErr.Error()
		return out
	}

	out.Status = domain.BatchStatusSucceeded
	out.ResultID = resultID
	return out
}

func (e *Executor) finalizeBatchOp(
	ctx context.Context,
	op domain.Operation,
	outcomes []domain.BatchItemOutcome,
) (domain.Operation, error) {
	outcomesJSON := encodeJSON(outcomes)
	succeeded, failed, unknown := SummarizeBatchOutcomes(outcomes)

	var (
		toPhase domain.Phase
		patch   store.OpPatch
		detail  ops.EventDetail
	)
	patch.ContainerIDsJSON = outcomesJSON
	detail.Reason = fmt.Sprintf("succeeded=%d failed=%d unknown=%d", succeeded, failed, unknown)

	switch {
	case succeeded == 0 && unknown > 0 && failed == 0:
		toPhase = domain.OUTCOME_UNKNOWN
		oe := outcomeUnknownOpError(fmt.Sprintf("all %d batch items had unknown outcome", unknown))
		patch.ErrorJSON = encodeOpError(oe)
		detail.ErrorCode = oe.Code
	case succeeded == 0 && failed > 0:
		toPhase = domain.FAILED
		oe := OpError{
			Code:    string(errs.CodeUpstreamError),
			Kind:    "batch_all_failed",
			Message: fmt.Sprintf("all %d batch items failed", failed),
		}
		patch.ErrorJSON = encodeOpError(oe)
		detail.ErrorCode = oe.Code
	default:
		toPhase = domain.PUBLISHED
		if failed > 0 || unknown > 0 {
			oe := OpError{
				Code:    "partial_failure",
				Kind:    "batch_partial_failure",
				Message: fmt.Sprintf("batch completed with %d succeeded, %d failed, %d unknown", succeeded, failed, unknown),
			}
			patch.ErrorJSON = encodeOpError(oe)
		}
	}

	if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
		domain.PUBLISHING, toPhase,
		patch,
		detail,
	); err != nil {
		return domain.Operation{}, err
	}
	return e.db.Operations().Get(ctx, op.ID)
}
