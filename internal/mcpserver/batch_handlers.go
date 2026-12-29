package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

type batchActionOutput struct {
	OpID           string                    `json:"op_id,omitempty"`
	Kind           string                    `json:"kind,omitempty"`
	Account        string                    `json:"account,omitempty"`
	Phase          string                    `json:"phase"`
	ConfirmChannel string                    `json:"confirm_channel,omitempty"`
	ApprovalURL    string                    `json:"approval_url,omitempty"`
	ExpiresAt      string                    `json:"expires_at,omitempty"`
	PreviewText    string                    `json:"preview_text,omitempty"`
	PayloadDigest  string                    `json:"payload_digest,omitempty"`
	PlannedCalls   []string                  `json:"planned_calls,omitempty"`
	Warnings       []string                  `json:"warnings,omitempty"`
	Outcomes       []domain.BatchItemOutcome `json:"outcomes,omitempty"`
	SucceededCount int                       `json:"succeeded_count,omitempty"`
	FailedCount    int                       `json:"failed_count,omitempty"`
	UnknownCount   int                       `json:"unknown_count,omitempty"`
}

func decodeRawMap(raw json.RawMessage) (map[string]any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return map[string]any{}, nil
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, errs.InvalidArgument("arguments", fmt.Sprintf("invalid arguments: %v", err))
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, nil
}

// ---- ig_batch_comment_actions (STORY-27-02) ------------------------------------------

func (s *Server) handleIGBatchCommentActions(ctx context.Context, call Call) (Reply, error) {
	rawMap, err := decodeRawMap(call.Args)
	if err != nil {
		return nil, err
	}
	intent, err := tools.ParseIGBatchCommentActions(rawMap)
	if err != nil {
		return nil, err
	}

	acct, client, _, err := s.resolveIGClient(ctx, "ig_batch_comment_actions", intent.Account)
	if err != nil {
		return nil, err
	}
	if s.opts.Ops == nil || s.opts.Gate == nil {
		return nil, errs.New(errs.CodeUnavailable, "confirmation services are not configured")
	}

	// Bind canonical account ID for stable digest across round 1 and round 2.
	intent.Account = acct.ID
	digest, err := intent.PayloadDigest()
	if err != nil {
		return nil, errs.InvalidArgument("arguments", err.Error())
	}

	class := publish.IGBatchConfirmClass(intent)
	meta := callMetaFrom(ctx)
	principal := meta.principal
	isRoundTwo := call.Responses != nil || call.State != ""
	now := s.now()
	gateIn := confirm.GateInput{
		Class:           class,
		Caps:            meta.caps,
		Era:             confirm.ParseEra(meta.era),
		Transport:       meta.transport,
		Mode:            confirm.Mode(s.opts.Config.Mode),
		ToolCodeEnabled: s.opts.ToolCodeEnabled,
		Source:          confirm.SourceInteractive,
		Now:             now,
	}

	if !isRoundTwo {
		preRes, preErr := publish.PreflightIGBatch(ctx, client, s.opts.Clock, intent, publish.IGBatchPreflightOptions{
			AccountID:        acct.ID,
			IGDMEnabled:      s.opts.Config.IGDM.Enabled,
			IsActionDisabled: s.isActionDisabled,
			Breaker:          s.opts.Breaker,
		})
		if preErr != nil {
			return nil, s.handleIGCallError(ctx, acct, preErr)
		}

		preview := buildIGBatchPreview(acct, intent, preRes)
		planned := buildIGBatchPlannedCalls(intent)
		if intent.DryRun || s.isDryRun() {
			return Result{
				Text: fmt.Sprintf("DRY_RUN (ig_batch_comment_actions): %s", preview),
				Structured: batchActionOutput{
					Kind:          string(domain.KindIGBatchCommentActions),
					Account:       acct.Handle,
					Phase:         "DRY_RUN",
					PreviewText:   preview,
					PayloadDigest: digest,
					PlannedCalls:  planned,
					Warnings:      preRes.Warnings,
				},
			}, nil
		}

		op, prepErr := s.opts.Ops.Prepare(ctx, ops.PrepareInput{
			Principal: principal,
			AccountID: acct.ID,
			Intent:    intent,
			Preview:   preview,
			Actor:     ops.ActorAgent,
		})
		if prepErr != nil {
			return nil, prepErr
		}
		s.notifyResourceUpdated(ctx, ops.OperationResourceURI(op.ID))

		gateIn.Op = confirm.OpMeta{
			ID:        op.ID,
			Digest:    op.PayloadDigest,
			Principal: op.PrincipalID,
			Preview:   op.PreviewText,
			ExpiresAt: op.ExpiresAt,
		}
		dec := s.opts.Gate.Decide(gateIn)
		s.recordIGGateAudit(ctx, principal, ops.ActorAgent, op.ID, class, dec)

		switch d := dec.(type) {
		case confirm.NeedInput:
			return NeedInput{
				Form: Form{
					Message: d.Form.Message,
					Schema:  d.Form.Schema,
				},
				State: d.RequestState,
			}, nil
		case confirm.Pending:
			if d.Channel == confirm.ChannelApprovalLink && s.opts.LinkIssuer != nil {
				_, approvalURL, expiresAt, linkErr := s.opts.LinkIssuer.Issue(ctx, op)
				if linkErr != nil {
					_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "approval_link_failed")
					return nil, linkErr
				}
				expStr := expiresAt.UTC().Format(time.RFC3339)
				op.ConfirmChannel = string(confirm.ChannelApprovalLink)
				return Result{
					Text: fmt.Sprintf("Human approval required. Open this link to review and approve operation %s (expires %s): %s", op.ID, expStr, approvalURL),
					Structured: batchActionOutput{
						OpID:           op.ID,
						Kind:           string(domain.KindIGBatchCommentActions),
						Account:        acct.Handle,
						Phase:          string(op.Phase),
						ConfirmChannel: op.ConfirmChannel,
						ApprovalURL:    approvalURL,
						ExpiresAt:      expStr,
						Warnings:       preRes.Warnings,
					},
				}, nil
			}
			if d.Channel == confirm.ChannelToolCode {
				s.rememberOpMeta(op)
				reqRes, codeErr := s.opts.Ops.RequestCode(ctx, principal, op.ID, confirm.Mode(s.opts.Config.Mode), s.opts.ToolCodeEnabled)
				if codeErr != nil {
					s.forgetOpMeta(op.ID)
					_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "tool_code_failed")
					return nil, codeErr
				}
				op.ConfirmChannel = reqRes.Channel
				return Result{
					Text: reqRes.Instruction,
					Structured: batchActionOutput{
						OpID:           op.ID,
						Kind:           string(domain.KindIGBatchCommentActions),
						Account:        acct.Handle,
						Phase:          string(op.Phase),
						ConfirmChannel: op.ConfirmChannel,
						Warnings:       preRes.Warnings,
					},
				}, nil
			}
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "confirmation_channel_unavailable")
			return nil, errs.New(
				errs.CodeConfirmationDenied,
				"no_confirmation_channel",
				errs.WithDetails{"reason": "no_confirmation_channel"},
				errs.WithHint("approval_link is not configured; use an MCP client with MRTR or elicitation form support"),
			)
		case confirm.Deny:
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, d.Reason)
			return nil, d.Err()
		case confirm.Proceed:
			return s.finishIGBatchOp(ctx, acct, d.Approval)
		default:
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "unexpected_gate_decision")
			return nil, errs.New(errs.CodeInternal, "unexpected confirmation gate decision")
		}
	}

	// Round two: verify single-use PREPARED state and confirm.Gate cryptographic state.
	opID, ok := peekStateOpID(call.State)
	if !ok {
		return nil, errs.New(errs.CodeConfirmationMismatch, "confirmation state is invalid")
	}

	opView, err := s.opts.Ops.Get(ctx, principal, opID)
	if err != nil {
		return nil, errs.New(errs.CodeConfirmationMismatch, "confirmation state does not match an active operation")
	}
	if opView.Phase != domain.PREPARED {
		return nil, errs.New(
			errs.CodeConfirmationMismatch,
			fmt.Sprintf("operation %s is no longer PREPARED (phase %s)", opID, opView.Phase),
		)
	}

	gateIn.Op = confirm.OpMeta{
		ID:        opID,
		Digest:    digest,
		Principal: principal,
		Preview:   opView.PreviewText,
	}
	if opView.ExpiresAt != nil {
		gateIn.Op.ExpiresAt = opView.ExpiresAt.UTC()
	}
	gateIn.RequestState = call.State
	gateIn.Responses = mapElicitResponse(call.Responses)

	dec := s.opts.Gate.Decide(gateIn)
	s.recordIGGateAudit(ctx, principal, ops.HumanActor(principal), opID, class, dec)

	switch d := dec.(type) {
	case confirm.Proceed:
		return s.finishIGBatchOp(ctx, acct, d.Approval)
	case confirm.Deny:
		if d.Reason == "rejected_by_human" {
			rejOp, rejErr := s.opts.Ops.Reject(ctx, opID, principal)
			if rejErr != nil {
				return nil, rejErr
			}
			s.notifyResourceUpdated(ctx, ops.OperationResourceURI(rejOp.ID))
			return Result{
				Structured: batchActionOutput{
					OpID:           rejOp.ID,
					Kind:           string(domain.KindIGBatchCommentActions),
					Account:        acct.Handle,
					Phase:          string(rejOp.Phase),
					ConfirmChannel: rejOp.ConfirmChannel,
				},
			}, nil
		}
		return nil, d.Err()
	case confirm.NeedInput, confirm.Pending:
		return nil, errs.New(errs.CodeConfirmationMismatch, "confirmation round two did not produce a final decision")
	default:
		return nil, errs.New(errs.CodeInternal, "unexpected confirmation gate decision")
	}
}

func (s *Server) finishIGBatchOp(ctx context.Context, acct accounts.Account, approval confirm.Approval) (Reply, error) {
	approvedOp, err := s.opts.Ops.Approve(ctx, approval)
	if err != nil {
		return nil, err
	}
	s.notifyResourceUpdated(ctx, ops.OperationResourceURI(approvedOp.ID))

	if s.opts.Executor == nil {
		return nil, errs.New(errs.CodeUnavailable, "publish executor is not configured")
	}

	finalOp, outcomes, execErr := s.opts.Executor.ExecuteIGBatchCommentActions(ctx, approval, publish.IGBatchExecOptions{
		IGDMEnabled:      s.opts.Config.IGDM.Enabled,
		IsActionDisabled: s.isActionDisabled,
		Breaker:          s.opts.Breaker,
	})
	s.notifyResourceUpdated(ctx, ops.OperationResourceURI(approvedOp.ID))
	if execErr != nil {
		return nil, execErr
	}

	succeeded, failed, unknown := publish.SummarizeBatchOutcomes(outcomes)
	return Result{
		Text: fmt.Sprintf("ig_batch_comment_actions %s (%s): %d succeeded, %d failed, %d unknown",
			finalOp.ID, finalOp.Phase, succeeded, failed, unknown),
		Structured: batchActionOutput{
			OpID:           finalOp.ID,
			Kind:           string(domain.KindIGBatchCommentActions),
			Account:        acct.Handle,
			Phase:          string(finalOp.Phase),
			ConfirmChannel: finalOp.ConfirmChannel,
			Outcomes:       outcomes,
			SucceededCount: succeeded,
			FailedCount:    failed,
			UnknownCount:   unknown,
		},
	}, nil
}

// ---- threads_batch_reply_actions (STORY-27-03) ---------------------------------------

func (s *Server) handleThreadsBatchReplyActions(ctx context.Context, call Call) (Reply, error) {
	rawMap, err := decodeRawMap(call.Args)
	if err != nil {
		return nil, err
	}
	intent, err := tools.ParseThreadsBatchReplyActions(rawMap)
	if err != nil {
		return nil, err
	}

	if s.opts.Accounts == nil || s.opts.Ops == nil || s.opts.Gate == nil {
		return nil, errs.New(errs.CodeUnavailable, "publishing confirmation services are not configured")
	}

	meta := callMetaFrom(ctx)
	principal := meta.principal
	isRoundTwo := call.Responses != nil || call.State != ""

	ref, err := s.opts.Accounts.Resolve(ctx, principal, intent.Account)
	if err != nil {
		if isRoundTwo {
			if e, ok := errs.As(err); ok && e.Code == errs.CodeNotFound {
				return nil, errs.New(errs.CodeConfirmationMismatch, "confirmation arguments do not match any connected account")
			}
		}
		return nil, err
	}

	intent.Account = ref.ID
	digest, err := intent.PayloadDigest()
	if err != nil {
		return nil, errs.InvalidArgument("arguments", err.Error())
	}

	class := confirm.ClassWrite
	now := s.now()
	gateIn := confirm.GateInput{
		Class:           class,
		Caps:            meta.caps,
		Era:             confirm.ParseEra(meta.era),
		Transport:       meta.transport,
		Mode:            confirm.Mode(s.opts.Config.Mode),
		ToolCodeEnabled: s.opts.ToolCodeEnabled,
		Source:          confirm.SourceInteractive,
		Now:             now,
	}

	if !isRoundTwo {
		var quotaReader publish.QuotaUsageReader
		if s.opts.Quota != nil {
			quotaReader = s.opts.Quota
		}
		warnings, preErr := publish.PreflightThreadsBatch(ctx, intent, publish.ThreadsBatchPreflightOptions{
			AccountID:        ref.ID,
			IsActionDisabled: s.isActionDisabled,
			Breaker:          s.opts.Breaker,
			QuotaUsage:       quotaReader,
		})
		if preErr != nil {
			return nil, preErr
		}

		preview := buildThreadsBatchPreview(ref, intent, warnings)
		planned := buildThreadsBatchPlannedCalls(intent)
		if intent.DryRun || s.isDryRun() {
			return Result{
				Text: fmt.Sprintf("DRY_RUN (threads_batch_reply_actions): %s", preview),
				Structured: batchActionOutput{
					Kind:          string(domain.KindThreadsBatchReplyActions),
					Account:       ref.Handle,
					Phase:         "DRY_RUN",
					PreviewText:   preview,
					PayloadDigest: digest,
					PlannedCalls:  planned,
					Warnings:      warnings,
				},
			}, nil
		}

		op, prepErr := s.opts.Ops.Prepare(ctx, ops.PrepareInput{
			Principal: principal,
			AccountID: ref.ID,
			Intent:    intent,
			Preview:   preview,
			Actor:     ops.ActorAgent,
		})
		if prepErr != nil {
			return nil, prepErr
		}
		s.notifyResourceUpdated(ctx, ops.OperationResourceURI(op.ID))

		gateIn.Op = confirm.OpMeta{
			ID:        op.ID,
			Digest:    op.PayloadDigest,
			Principal: op.PrincipalID,
			Preview:   op.PreviewText,
			ExpiresAt: op.ExpiresAt,
		}
		dec := s.opts.Gate.Decide(gateIn)
		s.recordIGGateAudit(ctx, principal, ops.ActorAgent, op.ID, class, dec)

		switch d := dec.(type) {
		case confirm.NeedInput:
			return NeedInput{
				Form: Form{
					Message: d.Form.Message,
					Schema:  d.Form.Schema,
				},
				State: d.RequestState,
			}, nil
		case confirm.Pending:
			if d.Channel == confirm.ChannelApprovalLink && s.opts.LinkIssuer != nil {
				_, approvalURL, expiresAt, linkErr := s.opts.LinkIssuer.Issue(ctx, op)
				if linkErr != nil {
					_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "approval_link_failed")
					return nil, linkErr
				}
				expStr := expiresAt.UTC().Format(time.RFC3339)
				op.ConfirmChannel = string(confirm.ChannelApprovalLink)
				return Result{
					Text: fmt.Sprintf("Human approval required. Open this link to review and approve operation %s (expires %s): %s", op.ID, expStr, approvalURL),
					Structured: batchActionOutput{
						OpID:           op.ID,
						Kind:           string(domain.KindThreadsBatchReplyActions),
						Account:        ref.Handle,
						Phase:          string(op.Phase),
						ConfirmChannel: op.ConfirmChannel,
						ApprovalURL:    approvalURL,
						ExpiresAt:      expStr,
						Warnings:       warnings,
					},
				}, nil
			}
			if d.Channel == confirm.ChannelToolCode {
				s.rememberOpMeta(op)
				reqRes, codeErr := s.opts.Ops.RequestCode(ctx, principal, op.ID, confirm.Mode(s.opts.Config.Mode), s.opts.ToolCodeEnabled)
				if codeErr != nil {
					s.forgetOpMeta(op.ID)
					_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "tool_code_failed")
					return nil, codeErr
				}
				op.ConfirmChannel = reqRes.Channel
				return Result{
					Text: reqRes.Instruction,
					Structured: batchActionOutput{
						OpID:           op.ID,
						Kind:           string(domain.KindThreadsBatchReplyActions),
						Account:        ref.Handle,
						Phase:          string(op.Phase),
						ConfirmChannel: op.ConfirmChannel,
						Warnings:       warnings,
					},
				}, nil
			}
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "confirmation_channel_unavailable")
			return nil, errs.New(
				errs.CodeConfirmationDenied,
				"no_confirmation_channel",
				errs.WithDetails{"reason": "no_confirmation_channel"},
				errs.WithHint("approval_link is not configured; use an MCP client with MRTR or elicitation form support"),
			)
		case confirm.Deny:
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, d.Reason)
			return nil, d.Err()
		case confirm.Proceed:
			return s.finishThreadsBatchOp(ctx, ref, d.Approval)
		default:
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "unexpected_gate_decision")
			return nil, errs.New(errs.CodeInternal, "unexpected confirmation gate decision")
		}
	}

	opID, ok := peekStateOpID(call.State)
	if !ok {
		return nil, errs.New(errs.CodeConfirmationMismatch, "confirmation state is invalid")
	}

	opView, err := s.opts.Ops.Get(ctx, principal, opID)
	if err != nil {
		return nil, errs.New(errs.CodeConfirmationMismatch, "confirmation state does not match an active operation")
	}
	if opView.Phase != domain.PREPARED {
		return nil, errs.New(
			errs.CodeConfirmationMismatch,
			fmt.Sprintf("operation %s is no longer PREPARED (phase %s)", opID, opView.Phase),
		)
	}

	gateIn.Op = confirm.OpMeta{
		ID:        opID,
		Digest:    digest,
		Principal: principal,
		Preview:   opView.PreviewText,
	}
	if opView.ExpiresAt != nil {
		gateIn.Op.ExpiresAt = opView.ExpiresAt.UTC()
	}
	gateIn.RequestState = call.State
	gateIn.Responses = mapElicitResponse(call.Responses)

	dec := s.opts.Gate.Decide(gateIn)
	s.recordIGGateAudit(ctx, principal, ops.HumanActor(principal), opID, class, dec)

	switch d := dec.(type) {
	case confirm.Proceed:
		return s.finishThreadsBatchOp(ctx, ref, d.Approval)
	case confirm.Deny:
		if d.Reason == "rejected_by_human" {
			rejOp, rejErr := s.opts.Ops.Reject(ctx, opID, principal)
			if rejErr != nil {
				return nil, rejErr
			}
			s.notifyResourceUpdated(ctx, ops.OperationResourceURI(rejOp.ID))
			return Result{
				Structured: batchActionOutput{
					OpID:           rejOp.ID,
					Kind:           string(domain.KindThreadsBatchReplyActions),
					Account:        ref.Handle,
					Phase:          string(rejOp.Phase),
					ConfirmChannel: rejOp.ConfirmChannel,
				},
			}, nil
		}
		return nil, d.Err()
	case confirm.NeedInput, confirm.Pending:
		return nil, errs.New(errs.CodeConfirmationMismatch, "confirmation round two did not produce a final decision")
	default:
		return nil, errs.New(errs.CodeInternal, "unexpected confirmation gate decision")
	}
}

func (s *Server) finishThreadsBatchOp(ctx context.Context, ref domain.AccountRef, approval confirm.Approval) (Reply, error) {
	approvedOp, err := s.opts.Ops.Approve(ctx, approval)
	if err != nil {
		return nil, err
	}
	s.notifyResourceUpdated(ctx, ops.OperationResourceURI(approvedOp.ID))

	if s.opts.Executor == nil {
		return nil, errs.New(errs.CodeUnavailable, "publish executor is not configured")
	}

	finalOp, outcomes, execErr := s.opts.Executor.ExecuteThreadsBatchReplyActions(ctx, approval, publish.ThreadsBatchExecOptions{
		IsActionDisabled: s.isActionDisabled,
		Breaker:          s.opts.Breaker,
		Ledger:           s.opts.Quota,
	})
	s.notifyResourceUpdated(ctx, ops.OperationResourceURI(approvedOp.ID))
	if execErr != nil {
		return nil, execErr
	}

	succeeded, failed, unknown := publish.SummarizeBatchOutcomes(outcomes)
	return Result{
		Text: fmt.Sprintf("threads_batch_reply_actions %s (%s): %d succeeded, %d failed, %d unknown",
			finalOp.ID, finalOp.Phase, succeeded, failed, unknown),
		Structured: batchActionOutput{
			OpID:           finalOp.ID,
			Kind:           string(domain.KindThreadsBatchReplyActions),
			Account:        ref.Handle,
			Phase:          string(finalOp.Phase),
			ConfirmChannel: finalOp.ConfirmChannel,
			Outcomes:       outcomes,
			SucceededCount: succeeded,
			FailedCount:    failed,
			UnknownCount:   unknown,
		},
	}, nil
}

// ---- Preview & planned call builders -------------------------------------------------

func formatOpCounts(counts map[string]int) string {
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%d", k, counts[k]))
	}
	return strings.Join(parts, ", ")
}

func buildIGBatchPreview(acct accounts.Account, intent domain.IGBatchCommentActionsIntent, pre publish.IGBatchPreflightResult) string {
	counts := make(map[string]int)
	for _, a := range intent.Actions {
		counts[a.Op]++
	}
	var b strings.Builder
	label := "Instagram batch comment actions"
	if intent.HasDestructive() {
		label = "DESTRUCTIVE Instagram batch comment actions"
	}
	_, _ = fmt.Fprintf(&b, "%s on @%s (%d items: %s)", label, acct.Handle, len(intent.Actions), formatOpCounts(counts))
	for i, a := range intent.Actions {
		target := a.CommentID
		if target == "" {
			target = a.MediaID
		}
		_, _ = fmt.Fprintf(&b, "\n- [%d] %s target=%s", i, a.Op, target)
		if cm, ok := pre.Targets[a.CommentID]; ok {
			_, _ = fmt.Fprintf(&b, " by=%s text=%s", wrapUntrustedText(cm.Username), wrapUntrustedText(cm.Text))
		}
	}
	for _, w := range pre.Warnings {
		_, _ = fmt.Fprintf(&b, "\nwarning: %s", w)
	}
	return b.String()
}

func buildIGBatchPlannedCalls(intent domain.IGBatchCommentActionsIntent) []string {
	calls := make([]string, 0, len(intent.Actions))
	for _, a := range intent.Actions {
		switch a.Op {
		case domain.IGBatchOpReply:
			calls = append(calls, fmt.Sprintf("POST /%s/replies", a.CommentID))
		case domain.IGBatchOpComment:
			calls = append(calls, fmt.Sprintf("POST /%s/comments", a.MediaID))
		case domain.IGBatchOpHide:
			calls = append(calls, fmt.Sprintf("POST /%s?hide=true", a.CommentID))
		case domain.IGBatchOpUnhide:
			calls = append(calls, fmt.Sprintf("POST /%s?hide=false", a.CommentID))
		case domain.IGBatchOpDelete:
			calls = append(calls, fmt.Sprintf("DELETE /%s", a.CommentID))
		case domain.IGBatchOpPrivateReply:
			calls = append(calls, fmt.Sprintf("POST /{ig_user_id}/messages (comment_id=%s)", a.CommentID))
		}
	}
	return calls
}

func buildThreadsBatchPreview(ref domain.AccountRef, intent domain.ThreadsBatchReplyActionsIntent, warnings []string) string {
	counts := make(map[string]int)
	for _, a := range intent.Actions {
		counts[a.Op]++
	}
	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Threads batch reply actions on @%s (%d items: %s)", ref.Handle, len(intent.Actions), formatOpCounts(counts))
	for i, a := range intent.Actions {
		target := a.ReplyID
		if target == "" {
			target = a.PostID
		}
		_, _ = fmt.Fprintf(&b, "\n- [%d] %s target=%s", i, a.Op, target)
	}
	for _, w := range warnings {
		_, _ = fmt.Fprintf(&b, "\nwarning: %s", w)
	}
	return b.String()
}

func buildThreadsBatchPlannedCalls(intent domain.ThreadsBatchReplyActionsIntent) []string {
	calls := make([]string, 0, len(intent.Actions))
	for _, a := range intent.Actions {
		switch a.Op {
		case domain.ThreadsBatchOpReply:
			target := a.ReplyID
			if target == "" {
				target = a.PostID
			}
			calls = append(calls, fmt.Sprintf("POST /{user_id}/threads + threads_publish (reply_to=%s)", target))
		case domain.ThreadsBatchOpHide:
			calls = append(calls, fmt.Sprintf("POST /%s/manage_reply?hide=true", a.ReplyID))
		case domain.ThreadsBatchOpUnhide:
			calls = append(calls, fmt.Sprintf("POST /%s/manage_reply?hide=false", a.ReplyID))
		case domain.ThreadsBatchOpApprovePending:
			calls = append(calls, fmt.Sprintf("POST /%s/manage_pending_reply?approve=true", a.ReplyID))
		case domain.ThreadsBatchOpIgnorePending:
			calls = append(calls, fmt.Sprintf("POST /%s/manage_pending_reply?approve=false", a.ReplyID))
		}
	}
	return calls
}
