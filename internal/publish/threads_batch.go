package publish

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

// QuotaUsageReader reads rolling 24-hour quota usage (satisfied by *quota.Ledger).
type QuotaUsageReader interface {
	Usage(ctx context.Context, accountID string, bucket domain.Bucket) (quota.Usage, error)
}

// ThreadsBatchPreflightOptions configures PreflightThreadsBatch.
type ThreadsBatchPreflightOptions struct {
	AccountID        string
	IsActionDisabled func(toolName string) bool
	Breaker          BreakerChecker
	QuotaUsage       QuotaUsageReader
}

// PreflightThreadsBatch checks policy.disabled_actions per sub-op, write circuit breaker,
// and BucketReplies headroom BEFORE confirmation (STORY-27-03).
func PreflightThreadsBatch(
	ctx context.Context,
	intent domain.ThreadsBatchReplyActionsIntent,
	opts ThreadsBatchPreflightOptions,
) ([]string, error) {
	replyCount := 0
	for i, act := range intent.Actions {
		if opts.IsActionDisabled != nil {
			toolName := tools.SubOpToPolicyAction("threads", act.Op)
			if toolName != "" && opts.IsActionDisabled(toolName) {
				return nil, errs.New(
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
		if act.Op == domain.ThreadsBatchOpReply {
			replyCount++
		}
	}

	if opts.Breaker != nil && opts.AccountID != "" {
		if err := opts.Breaker.Check(ctx, opts.AccountID, domain.BucketReplies); err != nil {
			return nil, err
		}
	}

	if replyCount > 0 && opts.QuotaUsage != nil && opts.AccountID != "" {
		usage, err := opts.QuotaUsage.Usage(ctx, opts.AccountID, domain.BucketReplies)
		if err != nil {
			return nil, err
		}
		if usage.Remaining < replyCount {
			return nil, errs.New(
				errs.CodeQuotaExceeded,
				fmt.Sprintf("insufficient Threads replies quota: batch needs %d replies, only %d remaining (limit %d)", replyCount, usage.Remaining, usage.Limit),
				errs.WithDetails{
					"bucket":    string(domain.BucketReplies),
					"needed":    replyCount,
					"remaining": usage.Remaining,
					"limit":     usage.Limit,
				},
				errs.WithHint("Wait for the rolling 24h replies quota to reset or reduce the number of reply actions in the batch."),
			)
		}
	}

	return nil, nil
}

// ThreadsBatchExecOptions configures ExecuteThreadsBatchReplyActions.
type ThreadsBatchExecOptions struct {
	IsActionDisabled func(toolName string) bool
	Breaker          BreakerChecker
	Ledger           *quota.Ledger
}

// ExecuteThreadsBatchReplyActions validates approval (Invariant I2) and executes an approved
// threads_batch_reply_actions operation sequentially with partial-failure isolation,
// incrementing BucketReplies atomically ONLY for succeeded replies (STORY-27-03).
func (e *Executor) ExecuteThreadsBatchReplyActions(
	ctx context.Context,
	approval confirm.Approval,
	opts ThreadsBatchExecOptions,
) (domain.Operation, []domain.BatchItemOutcome, error) {
	if e == nil || e.db == nil || e.clk == nil || e.api == nil || e.tokens == nil {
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
	if domain.Kind(op.Kind) != domain.KindThreadsBatchReplyActions {
		return domain.Operation{}, nil, errs.InvalidArgument("kind", fmt.Sprintf("expected %s, got %s", domain.KindThreadsBatchReplyActions, op.Kind))
	}

	var intent domain.ThreadsBatchReplyActionsIntent
	if err := json.Unmarshal([]byte(op.IntentJSON), &intent); err != nil {
		return domain.Operation{}, nil, errs.New(errs.CodeInternal, fmt.Sprintf("publish: decode threads_batch_reply_actions intent: %v", err))
	}
	computedDigest, err := domain.PayloadDigest(intent)
	if err != nil || computedDigest != op.PayloadDigest {
		return domain.Operation{}, nil, errs.New(errs.CodeConfirmationMismatch, "operation intent digest mismatch")
	}

	var quotaReader QuotaUsageReader
	if opts.Ledger != nil {
		quotaReader = opts.Ledger
	}
	if _, preErr := PreflightThreadsBatch(ctx, intent, ThreadsBatchPreflightOptions{
		AccountID:        op.AccountID,
		IsActionDisabled: opts.IsActionDisabled,
		Breaker:          opts.Breaker,
		QuotaUsage:       quotaReader,
	}); preErr != nil {
		failedOp, fErr := e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(preErr), preErr, "")
		return failedOp, nil, fErr
	}

	var (
		finalOp  domain.Operation
		outcomes []domain.BatchItemOutcome
		finalErr error
	)

	useErr := e.tokens.UseAccount(ctx, op.PrincipalID, op.AccountID, func(ctx context.Context, acct domain.AccountRef, token string, _ []string) error {
		// Invariant I3: persist PUBLISHING via CAS BEFORE calling Meta.
		if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
			domain.APPROVED, domain.PUBLISHING,
			store.OpPatch{},
			ops.EventDetail{},
		); err != nil {
			return err
		}

		outcomes = make([]domain.BatchItemOutcome, 0, len(intent.Actions))
		for i, act := range intent.Actions {
			outcome := e.executeThreadsBatchItem(ctx, op, acct, token, i, act, opts.Ledger)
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
					Action:      "batch.threads." + act.Op,
					OpID:        op.ID,
					FromPhase:   domain.PUBLISHING,
					ToPhase:     domain.PUBLISHING,
					Detail:      detail,
				})
			}
		}

		finalOp, finalErr = e.finalizeBatchOp(context.WithoutCancel(ctx), op, outcomes)
		return nil
	})
	if useErr != nil {
		failedOp, fErr := e.failOp(context.WithoutCancel(ctx), op, domain.APPROVED, opErrorFromErr(useErr), useErr, "")
		return failedOp, nil, fErr
	}
	return finalOp, outcomes, finalErr
}

func (e *Executor) executeThreadsBatchItem(
	ctx context.Context,
	op domain.Operation,
	acct domain.AccountRef,
	token string,
	index int,
	act domain.ThreadsBatchReplyAction,
	ledger *quota.Ledger,
) domain.BatchItemOutcome {
	targetID := strings.TrimSpace(act.ReplyID)
	if targetID == "" {
		targetID = strings.TrimSpace(act.PostID)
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
	case domain.ThreadsBatchOpReply:
		containerID, createErr := e.api.CreateContainer(callCtx, token, acct.MetaUserID, threads.CreateContainerRequest{
			MediaType: "TEXT",
			Text:      act.Text,
			ReplyToID: targetID,
		})
		if createErr != nil {
			callErr = createErr
			break
		}
		if _, pollErr := pollContainerUntilReady(callCtx, e.api, e.clk, token, containerID, e.pollInitial, e.pollMax, e.pollBudget, e.guard, op.AccountID, domain.KindReply); pollErr != nil {
			callErr = pollErr
			break
		}
		pubID, pubErr := e.api.Publish(callCtx, token, acct.MetaUserID, containerID)
		if pubErr != nil {
			callErr = pubErr
			break
		}
		resultID = pubID
		// Increment BucketReplies atomically ONLY for succeeded replies.
		if ledger != nil {
			if resID, rErr := ledger.Reserve(context.WithoutCancel(ctx), op.AccountID, domain.BucketReplies, ChainLinkQuotaOpID(op.ID, index)); rErr == nil {
				_ = ledger.Commit(context.WithoutCancel(ctx), resID)
			}
		}
	case domain.ThreadsBatchOpHide:
		callErr = e.api.HideReply(callCtx, token, act.ReplyID)
		if callErr == nil {
			resultID = act.ReplyID
		}
	case domain.ThreadsBatchOpUnhide:
		callErr = e.api.UnhideReply(callCtx, token, act.ReplyID)
		if callErr == nil {
			resultID = act.ReplyID
		}
	case domain.ThreadsBatchOpApprovePending:
		callErr = e.api.ManagePendingReply(callCtx, token, act.ReplyID, true)
		if callErr == nil {
			resultID = act.ReplyID
		}
	case domain.ThreadsBatchOpIgnorePending:
		callErr = e.api.ManagePendingReply(callCtx, token, act.ReplyID, false)
		if callErr == nil {
			resultID = act.ReplyID
		}
	default:
		callErr = errs.InvalidArgument("op", fmt.Sprintf("unsupported threads batch op %q", act.Op))
	}

	if callErr != nil {
		observeUpstreamError(context.WithoutCancel(ctx), e.guard, op.AccountID, domain.KindReply, callErr)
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
