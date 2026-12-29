package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

// ---- ig_list_comments (STORY-17-02) --------------------------------------------------

type igCommentTextUntrusted struct {
	Untrusted bool   `json:"untrusted"`
	Source    string `json:"source"`
	Notice    string `json:"notice"`
	Text      string `json:"text"`
}

func makeIGUntrustedText(v string) igCommentTextUntrusted {
	return igCommentTextUntrusted{
		Untrusted: true,
		Source:    untrustedSource,
		Notice:    untrustedNotice,
		Text:      v,
	}
}

type igCommentView struct {
	ID         string                 `json:"id"`
	Text       igCommentTextUntrusted `json:"text"`
	Username   igCommentTextUntrusted `json:"username"`
	Timestamp  string                 `json:"timestamp"`
	LikeCount  int                    `json:"like_count"`
	Hidden     bool                   `json:"hidden"`
	ReplyCount int                    `json:"reply_count"`
}

type igListCommentsOutput struct {
	Comments   []igCommentView `json:"comments"`
	NextCursor string          `json:"next_cursor,omitempty"`
}

func (s *Server) handleIGListComments(ctx context.Context, call Call) (Reply, error) {
	// Validate arguments (media_id, limit 1..50, cursor syntax) BEFORE any Meta call.
	prelim, err := tools.ParseIGListCommentsArgs(call.Args, "")
	if err != nil {
		return nil, err
	}

	acct, client, _, err := s.resolveIGClient(ctx, "ig_list_comments", prelim.Account)
	if err != nil {
		return nil, err
	}

	parsed, err := tools.ParseIGListCommentsArgs(call.Args, domain.AccountID(acct.ID))
	if err != nil {
		return nil, err
	}

	page, err := client.ListComments(ctx, parsed.MediaID, parsed.Limit, parsed.Cursor)
	if err != nil {
		return nil, s.handleIGCallError(ctx, acct, err)
	}

	comments := make([]igCommentView, 0, len(page.Items))
	for _, cm := range page.Items {
		if !parsed.IncludeHidden && cm.Hidden {
			continue
		}
		ts := ""
		if !cm.Timestamp.IsZero() {
			ts = cm.Timestamp.UTC().Format(time.RFC3339)
		}
		comments = append(comments, igCommentView{
			ID:         cm.ID,
			Text:       makeIGUntrustedText(cm.Text),
			Username:   makeIGUntrustedText(cm.Username),
			Timestamp:  ts,
			LikeCount:  cm.LikeCount,
			Hidden:     cm.Hidden,
			ReplyCount: cm.ReplyCount,
		})
	}

	nextCursor := ""
	if page.After != "" {
		nextCursor = tools.EncodeIGCursor(domain.AccountID(acct.ID), page.After)
	}

	out := igListCommentsOutput{
		Comments:   comments,
		NextCursor: nextCursor,
	}

	if parsed.Format == string(FormatCompact) {
		compactItems := make([]CompactIGCommentItem, 0, len(comments))
		for _, cm := range comments {
			compactItems = append(compactItems, CompactIGCommentItem{
				ID:        cm.ID,
				Timestamp: cm.Timestamp,
				LikeCount: cm.LikeCount,
				Hidden:    cm.Hidden,
				Username:  cm.Username.Text,
				Text:      cm.Text.Text,
			})
		}
		return Result{
			Text:       FormatCompactIGComments(compactItems, nextCursor),
			Structured: out,
		}, nil
	}

	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Instagram comments on %s (%d):", parsed.MediaID, len(comments))
	for _, cm := range comments {
		_, _ = fmt.Fprintf(&b, "\n- id=%s by=%s text=%s likes=%d hidden=%t replies=%d",
			cm.ID,
			wrapUntrustedText(cm.Username.Text),
			wrapUntrustedText(cm.Text.Text),
			cm.LikeCount,
			cm.Hidden,
			cm.ReplyCount,
		)
	}
	if nextCursor != "" {
		_, _ = fmt.Fprintf(&b, "\nnext_cursor=%s", nextCursor)
	}

	return Result{
		Text:       b.String(),
		Structured: out,
	}, nil
}

// ---- Shared IG comment write pipeline (STORY-17-02, STORY-17-03) ---------------------

type igCommentPreviewTarget struct {
	ID       string                 `json:"id"`
	Username igCommentTextUntrusted `json:"username"`
	Text     igCommentTextUntrusted `json:"text"`
	Hidden   bool                   `json:"hidden"`
}

type igCommentActionPreview struct {
	Platform      string                  `json:"platform"`
	Action        string                  `json:"action"`
	Account       string                  `json:"account"`
	CommentID     string                  `json:"comment_id"`
	TargetComment *igCommentPreviewTarget `json:"target_comment,omitempty"`
	ReplyText     string                  `json:"reply_text,omitempty"`
	Hide          *bool                   `json:"hide,omitempty"`
	Destructive   bool                    `json:"destructive,omitempty"`
}

type igDryRunOutput struct {
	Kind          string   `json:"kind"`
	Account       string   `json:"account"`
	Phase         string   `json:"phase"`
	PreviewText   string   `json:"preview_text"`
	PayloadDigest string   `json:"payload_digest"`
	PlannedCalls  []string `json:"planned_calls"`
}

type igCommentOpSpec struct {
	toolName     string
	class        confirm.Class
	accountArg   string
	commentID    string
	dryRun       bool
	plannedCalls []string
	intent       domain.Intent
	buildResult  func(acct accounts.Account, op domain.Operation, approvalURL, expiresAt string) any
	buildPrev    func(acct accounts.Account, target instagram.Comment) string
}

func (s *Server) runIGCommentOp(ctx context.Context, call Call, spec igCommentOpSpec) (Reply, error) {
	acct, client, _, err := s.resolveIGClient(ctx, spec.toolName, spec.accountArg)
	if err != nil {
		return nil, err
	}

	if s.opts.Ops == nil || s.opts.Gate == nil {
		return nil, errs.New(errs.CodeUnavailable, "confirmation services are not configured")
	}

	// Bind AccountID into the intent for canonical digest stability.
	intent := bindIGCommentAccount(spec.intent, domain.AccountID(acct.ID))
	digest, err := domain.PayloadDigest(intent)
	if err != nil {
		return nil, errs.InvalidArgument("arguments", err.Error())
	}

	meta := callMetaFrom(ctx)
	principal := meta.principal
	isRoundTwo := call.Responses != nil || call.State != ""
	now := s.now()
	gateIn := confirm.GateInput{
		Class:           spec.class,
		Caps:            meta.caps,
		Era:             confirm.ParseEra(meta.era),
		Transport:       meta.transport,
		Mode:            confirm.Mode(s.opts.Config.Mode),
		ToolCodeEnabled: s.opts.ToolCodeEnabled,
		Source:          confirm.SourceInteractive,
		Now:             now,
	}

	if !isRoundTwo {
		if s.opts.Breaker != nil {
			if err := s.opts.Breaker.Check(ctx, acct.ID, domain.BucketIGPosts); err != nil {
				return nil, err
			}
		}

		// Read the target comment at prepare BEFORE creating an operation (STORY-17-02 AC3, STORY-17-03 AC6).
		target, getErr := client.GetComment(ctx, spec.commentID)
		if getErr != nil {
			return nil, s.handleIGCallError(ctx, acct, getErr)
		}

		preview := spec.buildPrev(acct, target)
		if spec.dryRun || s.isDryRun() {
			return Result{
				Text: fmt.Sprintf("DRY_RUN (%s): %s", spec.toolName, preview),
				Structured: igDryRunOutput{
					Kind:          string(intent.Kind()),
					Account:       acct.Handle,
					Phase:         "DRY_RUN",
					PreviewText:   preview,
					PayloadDigest: digest,
					PlannedCalls:  spec.plannedCalls,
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
		s.recordIGGateAudit(ctx, principal, ops.ActorAgent, op.ID, spec.class, dec)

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
					Text:       fmt.Sprintf("Human approval required. Open this link to review and approve operation %s (expires %s): %s", op.ID, expStr, approvalURL),
					Structured: spec.buildResult(acct, op, approvalURL, expStr),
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
					Text:       reqRes.Instruction,
					Structured: spec.buildResult(acct, op, "", ""),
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
			return s.finishIGCommentOp(ctx, acct, spec, d.Approval)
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
	s.recordIGGateAudit(ctx, principal, ops.HumanActor(principal), opID, spec.class, dec)

	switch d := dec.(type) {
	case confirm.Proceed:
		return s.finishIGCommentOp(ctx, acct, spec, d.Approval)
	case confirm.Deny:
		if d.Reason == "rejected_by_human" {
			rejOp, rejErr := s.opts.Ops.Reject(ctx, opID, principal)
			if rejErr != nil {
				return nil, rejErr
			}
			s.notifyResourceUpdated(ctx, ops.OperationResourceURI(rejOp.ID))
			return Result{
				Structured: spec.buildResult(acct, rejOp, "", ""),
			}, nil
		}
		return nil, d.Err()
	case confirm.NeedInput, confirm.Pending:
		return nil, errs.New(errs.CodeConfirmationMismatch, "confirmation round two did not produce a final decision")
	default:
		return nil, errs.New(errs.CodeInternal, "unexpected confirmation gate decision")
	}
}

func (s *Server) finishIGCommentOp(ctx context.Context, acct accounts.Account, spec igCommentOpSpec, approval confirm.Approval) (Reply, error) {
	approvedOp, err := s.opts.Ops.Approve(ctx, approval)
	if err != nil {
		return nil, err
	}
	s.notifyResourceUpdated(ctx, ops.OperationResourceURI(approvedOp.ID))

	if s.opts.Executor == nil {
		return nil, errs.New(errs.CodeUnavailable, "publish executor is not configured")
	}

	finalOp, execErr := s.opts.Executor.Execute(ctx, approval)
	s.notifyResourceUpdated(ctx, ops.OperationResourceURI(approvedOp.ID))
	if execErr != nil {
		return nil, execErr
	}

	return Result{
		Structured: spec.buildResult(acct, finalOp, "", ""),
	}, nil
}

func (s *Server) recordIGGateAudit(ctx context.Context, principal, actor, opID string, class confirm.Class, dec confirm.GateDecision) {
	detail := map[string]any{
		"decision": string(dec.Kind()),
		"class":    string(class),
	}
	switch d := dec.(type) {
	case confirm.Proceed:
		detail["channel"] = d.Approval.Channel()
		if s.opts.Metrics != nil {
			s.opts.Metrics.GateDecision(d.Approval.Channel(), "approved")
		}
	case confirm.NeedInput:
		detail["channel"] = string(d.Channel)
	case confirm.Pending:
		detail["channel"] = string(d.Channel)
	case confirm.Deny:
		detail["reason"] = d.Reason
		detail["code"] = string(d.Code)
		if s.opts.Metrics != nil {
			outcome := "denied"
			if d.Reason == "rejected_by_human" {
				outcome = "rejected"
			}
			s.opts.Metrics.GateDecision("none", outcome)
		}
	}
	s.recordAudit(ctx, audit.Entry{
		PrincipalID: principal,
		Actor:       actor,
		Action:      audit.ActGateDecision,
		Target:      opID,
		OpID:        opID,
		Detail:      detail,
	})
}

func bindIGCommentAccount(intent domain.Intent, acctID domain.AccountID) domain.Intent {
	switch in := intent.(type) {
	case domain.IGCommentReply:
		in.AccountID = acctID
		return in
	case domain.IGCommentHide:
		in.AccountID = acctID
		return in
	case domain.IGCommentDelete:
		in.AccountID = acctID
		return in
	case domain.PostIntent, domain.ReplyIntent, domain.RepostIntent, domain.ChainIntent,
		domain.DisconnectIntent, domain.HideReplyIntent, domain.UnhideReplyIntent,
		domain.DeletePostIntent, domain.ReviewReplyIntent, domain.IGPostIntent,
		domain.IGDMSend, domain.IGPrivateReply, domain.IGToggleComments,
		domain.IGDeleteMedia, domain.IGCollabRespond:
		return intent
	default:
		return intent
	}
}

// ---- ig_reply_comment (STORY-17-02) --------------------------------------------------

type igReplyCommentArgs struct {
	Account   string `json:"account"`
	CommentID string `json:"comment_id"`
	Text      string `json:"text"`
	DryRun    bool   `json:"dry_run,omitempty"`
}

type igReplyCommentOutput struct {
	OpID           string `json:"op_id"`
	Kind           string `json:"kind,omitempty"`
	Account        string `json:"account,omitempty"`
	Phase          string `json:"phase"`
	ConfirmChannel string `json:"confirm_channel,omitempty"`
	CommentID      string `json:"comment_id,omitempty"`
	ApprovalURL    string `json:"approval_url,omitempty"`
	ExpiresAt      string `json:"expires_at,omitempty"`
}

func (s *Server) handleIGReplyComment(ctx context.Context, call Call) (Reply, error) {
	var args igReplyCommentArgs
	if err := decodeArgsStrict(call.Args, &args); err != nil {
		return nil, err
	}
	intent, err := tools.ParseIGReplyComment(tools.IGReplyCommentInput{
		Account:   args.Account,
		CommentID: args.CommentID,
		Text:      args.Text,
	})
	if err != nil {
		return nil, err
	}

	return s.runIGCommentOp(ctx, call, igCommentOpSpec{
		toolName:     "ig_reply_comment",
		class:        confirm.ClassWrite,
		accountArg:   args.Account,
		commentID:    intent.CommentID,
		dryRun:       args.DryRun,
		plannedCalls: []string{fmt.Sprintf("POST /%s/replies", intent.CommentID)},
		intent:       intent,
		buildPrev: func(acct accounts.Account, target instagram.Comment) string {
			b, mErr := json.Marshal(igCommentActionPreview{
				Platform:  "instagram",
				Action:    "reply_comment",
				Account:   acct.Handle,
				CommentID: intent.CommentID,
				TargetComment: &igCommentPreviewTarget{
					ID:       target.ID,
					Username: makeIGUntrustedText(target.Username),
					Text:     makeIGUntrustedText(target.Text),
					Hidden:   target.Hidden,
				},
				ReplyText: intent.Text,
			})
			if mErr != nil {
				return fmt.Sprintf("Reply to Instagram comment %s as @%s", intent.CommentID, acct.Handle)
			}
			return string(b)
		},
		buildResult: func(acct accounts.Account, op domain.Operation, approvalURL, expiresAt string) any {
			return igReplyCommentOutput{
				OpID:           op.ID,
				Kind:           string(domain.KindIGCommentReply),
				Account:        acct.Handle,
				Phase:          string(op.Phase),
				ConfirmChannel: op.ConfirmChannel,
				CommentID:      op.MediaID,
				ApprovalURL:    approvalURL,
				ExpiresAt:      expiresAt,
			}
		},
	})
}

// ---- ig_hide_comment (STORY-17-03) ---------------------------------------------------

type igHideCommentArgs struct {
	Account   string `json:"account"`
	CommentID string `json:"comment_id"`
	Hide      *bool  `json:"hide"`
	DryRun    bool   `json:"dry_run,omitempty"`
}

type igHideCommentOutput struct {
	OpID           string `json:"op_id"`
	Kind           string `json:"kind,omitempty"`
	Account        string `json:"account,omitempty"`
	Phase          string `json:"phase"`
	ConfirmChannel string `json:"confirm_channel,omitempty"`
	CommentID      string `json:"comment_id,omitempty"`
	Hidden         bool   `json:"hidden"`
	ApprovalURL    string `json:"approval_url,omitempty"`
	ExpiresAt      string `json:"expires_at,omitempty"`
}

func (s *Server) handleIGHideComment(ctx context.Context, call Call) (Reply, error) {
	var args igHideCommentArgs
	if err := decodeArgsStrict(call.Args, &args); err != nil {
		return nil, err
	}
	commentID := strings.TrimSpace(args.CommentID)
	if commentID == "" {
		return nil, errs.InvalidArgument("comment_id", "comment_id is required")
	}
	if args.Hide == nil {
		return nil, errs.InvalidArgument("hide", "hide boolean is required")
	}
	hideVal := *args.Hide
	intent := domain.IGCommentHide{
		CommentID: commentID,
		Hide:      hideVal,
	}

	action := "hide_comment"
	if !hideVal {
		action = "unhide_comment"
	}

	return s.runIGCommentOp(ctx, call, igCommentOpSpec{
		toolName:     "ig_hide_comment",
		class:        confirm.ClassWrite,
		accountArg:   args.Account,
		commentID:    commentID,
		dryRun:       args.DryRun,
		plannedCalls: []string{fmt.Sprintf("POST /%s?hide=%t", commentID, hideVal)},
		intent:       intent,
		buildPrev: func(acct accounts.Account, target instagram.Comment) string {
			h := hideVal
			b, mErr := json.Marshal(igCommentActionPreview{
				Platform:  "instagram",
				Action:    action,
				Account:   acct.Handle,
				CommentID: commentID,
				TargetComment: &igCommentPreviewTarget{
					ID:       target.ID,
					Username: makeIGUntrustedText(target.Username),
					Text:     makeIGUntrustedText(target.Text),
					Hidden:   target.Hidden,
				},
				Hide: &h,
			})
			if mErr != nil {
				return fmt.Sprintf("%s %s as @%s", action, commentID, acct.Handle)
			}
			return string(b)
		},
		buildResult: func(acct accounts.Account, op domain.Operation, approvalURL, expiresAt string) any {
			return igHideCommentOutput{
				OpID:           op.ID,
				Kind:           string(domain.KindIGCommentHide),
				Account:        acct.Handle,
				Phase:          string(op.Phase),
				ConfirmChannel: op.ConfirmChannel,
				CommentID:      commentID,
				Hidden:         hideVal,
				ApprovalURL:    approvalURL,
				ExpiresAt:      expiresAt,
			}
		},
	})
}

// ---- ig_delete_comment (STORY-17-03) -------------------------------------------------

type igDeleteCommentArgs struct {
	Account   string `json:"account"`
	CommentID string `json:"comment_id"`
	DryRun    bool   `json:"dry_run,omitempty"`
}

type igDeleteCommentOutput struct {
	OpID           string `json:"op_id"`
	Kind           string `json:"kind,omitempty"`
	Account        string `json:"account,omitempty"`
	Phase          string `json:"phase"`
	ConfirmChannel string `json:"confirm_channel,omitempty"`
	CommentID      string `json:"comment_id,omitempty"`
	AlreadyAbsent  bool   `json:"already_absent,omitempty"`
	ApprovalURL    string `json:"approval_url,omitempty"`
	ExpiresAt      string `json:"expires_at,omitempty"`
}

func (s *Server) handleIGDeleteComment(ctx context.Context, call Call) (Reply, error) {
	var args igDeleteCommentArgs
	if err := decodeArgsStrict(call.Args, &args); err != nil {
		return nil, err
	}
	commentID := strings.TrimSpace(args.CommentID)
	if commentID == "" {
		return nil, errs.InvalidArgument("comment_id", "comment_id is required")
	}
	intent := domain.IGCommentDelete{
		CommentID: commentID,
	}

	return s.runIGCommentOp(ctx, call, igCommentOpSpec{
		toolName:     "ig_delete_comment",
		class:        confirm.ClassDestructive,
		accountArg:   args.Account,
		commentID:    commentID,
		dryRun:       args.DryRun,
		plannedCalls: []string{fmt.Sprintf("DELETE /%s", commentID)},
		intent:       intent,
		buildPrev: func(acct accounts.Account, target instagram.Comment) string {
			b, mErr := json.Marshal(igCommentActionPreview{
				Platform:  "instagram",
				Action:    "delete_comment",
				Account:   acct.Handle,
				CommentID: commentID,
				TargetComment: &igCommentPreviewTarget{
					ID:       target.ID,
					Username: makeIGUntrustedText(target.Username),
					Text:     makeIGUntrustedText(target.Text),
					Hidden:   target.Hidden,
				},
				Destructive: true,
			})
			if mErr != nil {
				return fmt.Sprintf("Permanently delete Instagram comment %s as @%s", commentID, acct.Handle)
			}
			return string(b)
		},
		buildResult: func(acct accounts.Account, op domain.Operation, approvalURL, expiresAt string) any {
			delRes := publish.ParseIGCommentDeleteResult(op)
			return igDeleteCommentOutput{
				OpID:           op.ID,
				Kind:           string(domain.KindIGCommentDelete),
				Account:        acct.Handle,
				Phase:          string(op.Phase),
				ConfirmChannel: op.ConfirmChannel,
				CommentID:      commentID,
				AlreadyAbsent:  delRes.AlreadyAbsent,
				ApprovalURL:    approvalURL,
				ExpiresAt:      expiresAt,
			}
		},
	})
}

// ---- ig_get_insights (STORY-17-04) ---------------------------------------------------

func (s *Server) handleIGGetInsights(ctx context.Context, call Call) (Reply, error) {
	parsed, err := tools.ParseIGInsightsArgs(call.Args, s.now())
	if err != nil {
		return nil, err
	}

	acct, client, _, err := s.resolveIGClient(ctx, "ig_get_insights", parsed.Account)
	if err != nil {
		return nil, err
	}

	insights, err := client.GetInsights(ctx, acct.MetaUserID, parsed.Request)
	if err != nil {
		return nil, s.handleIGCallError(ctx, acct, err)
	}

	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Instagram %s insights (%d metrics):", insights.Scope, len(insights.Values))
	for _, m := range insights.Values {
		if m.Value != nil {
			_, _ = fmt.Fprintf(&b, "\n- %s (%s): %d", m.Metric, m.Period, *m.Value)
		} else if len(m.BreakdownValues) > 0 {
			_, _ = fmt.Fprintf(&b, "\n- %s (%s): %d breakdown buckets", m.Metric, m.Period, len(m.BreakdownValues))
		} else {
			_, _ = fmt.Fprintf(&b, "\n- %s (%s): %d daily points", m.Metric, m.Period, len(m.Series))
		}
	}
	for _, w := range insights.Warnings {
		_, _ = fmt.Fprintf(&b, "\nwarning: %s", w)
	}

	return Result{
		Text:       b.String(),
		Structured: insights,
	}, nil
}
