package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

// ---- Shared IG engagement write pipeline (STORY-23-02, STORY-23-03) ------------------

type igEngagementOpSpec struct {
	toolName     string
	class        confirm.Class
	accountArg   string
	dryRun       bool
	plannedCalls []string
	intent       domain.Intent
	preflight    func(ctx context.Context, acct accounts.Account, client instagram.Client) (string, error)
	buildResult  func(acct accounts.Account, op domain.Operation, approvalURL, expiresAt string) any
}

func (s *Server) runIGEngagementOp(ctx context.Context, call Call, spec igEngagementOpSpec) (Reply, error) {
	acct, client, _, err := s.resolveIGClient(ctx, spec.toolName, spec.accountArg)
	if err != nil {
		return nil, err
	}

	if s.opts.Ops == nil || s.opts.Gate == nil {
		return nil, errs.New(errs.CodeUnavailable, "confirmation services are not configured")
	}

	intent := bindIGEngagementAccount(spec.intent, domain.AccountID(acct.ID))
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

		preview, preErr := spec.preflight(ctx, acct, client)
		if preErr != nil {
			return nil, s.handleIGCallError(ctx, acct, preErr)
		}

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
			return s.finishIGEngagementOp(ctx, acct, spec, d.Approval)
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
		return s.finishIGEngagementOp(ctx, acct, spec, d.Approval)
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

func (s *Server) finishIGEngagementOp(ctx context.Context, acct accounts.Account, spec igEngagementOpSpec, approval confirm.Approval) (Reply, error) {
	approvedOp, err := s.opts.Ops.Approve(ctx, approval)
	if err != nil {
		return nil, err
	}
	s.notifyResourceUpdated(ctx, ops.OperationResourceURI(approvedOp.ID))

	if s.opts.Executor == nil {
		return nil, errs.New(errs.CodeUnavailable, "publish executor is not configured")
	}

	finalOp, execErr := s.opts.Executor.ExecuteIGEngagement(ctx, approval)
	s.notifyResourceUpdated(ctx, ops.OperationResourceURI(approvedOp.ID))
	if execErr != nil {
		return nil, execErr
	}

	return Result{
		Structured: spec.buildResult(acct, finalOp, "", ""),
	}, nil
}

func bindIGEngagementAccount(intent domain.Intent, acctID domain.AccountID) domain.Intent {
	switch in := intent.(type) {
	case domain.IGToggleComments:
		in.AccountID = acctID
		return in
	case domain.IGDeleteMedia:
		in.AccountID = acctID
		return in
	case domain.IGCollabRespond:
		in.AccountID = acctID
		return in
	case domain.IGPrivateReply:
		in.AccountID = acctID
		return in
	default:
		return intent
	}
}

// ---- ig_toggle_comments (STORY-23-02) ------------------------------------------------

type igToggleCommentsPreview struct {
	Platform       string `json:"platform"`
	Action         string `json:"action"`
	Account        string `json:"account"`
	MediaID        string `json:"media_id"`
	CommentEnabled bool   `json:"comment_enabled"`
}

type igToggleCommentsOutput struct {
	OpID           string `json:"op_id"`
	Kind           string `json:"kind,omitempty"`
	Account        string `json:"account,omitempty"`
	Phase          string `json:"phase"`
	ConfirmChannel string `json:"confirm_channel,omitempty"`
	MediaID        string `json:"media_id,omitempty"`
	CommentEnabled bool   `json:"comment_enabled"`
	ApprovalURL    string `json:"approval_url,omitempty"`
	ExpiresAt      string `json:"expires_at,omitempty"`
}

func (s *Server) handleIGToggleComments(ctx context.Context, call Call) (Reply, error) {
	parsed, err := tools.ParseIGToggleCommentsArgs(call.Args)
	if err != nil {
		return nil, err
	}

	intent := domain.IGToggleComments{
		MediaID:        parsed.MediaID,
		CommentEnabled: parsed.CommentEnabled,
	}

	return s.runIGEngagementOp(ctx, call, igEngagementOpSpec{
		toolName:     "ig_toggle_comments",
		class:        confirm.ClassWrite,
		accountArg:   parsed.Account,
		dryRun:       parsed.DryRun,
		plannedCalls: []string{fmt.Sprintf("POST /%s?comment_enabled=%t", parsed.MediaID, parsed.CommentEnabled)},
		intent:       intent,
		preflight: func(_ context.Context, acct accounts.Account, _ instagram.Client) (string, error) {
			b, mErr := json.Marshal(igToggleCommentsPreview{
				Platform:       "instagram",
				Action:         "toggle_comments",
				Account:        acct.Handle,
				MediaID:        parsed.MediaID,
				CommentEnabled: parsed.CommentEnabled,
			})
			if mErr != nil {
				return fmt.Sprintf("Set comments enabled=%t on Instagram media %s as @%s", parsed.CommentEnabled, parsed.MediaID, acct.Handle), nil
			}
			return string(b), nil
		},
		buildResult: func(acct accounts.Account, op domain.Operation, approvalURL, expiresAt string) any {
			return igToggleCommentsOutput{
				OpID:           op.ID,
				Kind:           string(domain.KindIGToggleComments),
				Account:        acct.Handle,
				Phase:          string(op.Phase),
				ConfirmChannel: op.ConfirmChannel,
				MediaID:        parsed.MediaID,
				CommentEnabled: parsed.CommentEnabled,
				ApprovalURL:    approvalURL,
				ExpiresAt:      expiresAt,
			}
		},
	})
}

// ---- ig_delete_media (STORY-23-02) ---------------------------------------------------

type igMediaDeletePreviewTarget struct {
	ID        string                  `json:"id"`
	MediaType string                  `json:"media_type,omitempty"`
	Permalink string                  `json:"permalink,omitempty"`
	Caption   *igCommentTextUntrusted `json:"caption,omitempty"`
}

type igDeleteMediaPreview struct {
	Platform    string                      `json:"platform"`
	Action      string                      `json:"action"`
	Account     string                      `json:"account"`
	MediaID     string                      `json:"media_id"`
	TargetMedia *igMediaDeletePreviewTarget `json:"target_media,omitempty"`
	Destructive bool                        `json:"destructive"`
}

type igDeleteMediaOutput struct {
	OpID           string `json:"op_id"`
	Kind           string `json:"kind,omitempty"`
	Account        string `json:"account,omitempty"`
	Phase          string `json:"phase"`
	ConfirmChannel string `json:"confirm_channel,omitempty"`
	MediaID        string `json:"media_id,omitempty"`
	Deleted        bool   `json:"deleted,omitempty"`
	AlreadyAbsent  bool   `json:"already_absent,omitempty"`
	ApprovalURL    string `json:"approval_url,omitempty"`
	ExpiresAt      string `json:"expires_at,omitempty"`
}

func (s *Server) handleIGDeleteMedia(ctx context.Context, call Call) (Reply, error) {
	parsed, err := tools.ParseIGDeleteMediaArgs(call.Args)
	if err != nil {
		return nil, err
	}

	intent := domain.IGDeleteMedia{
		MediaID: parsed.MediaID,
	}

	return s.runIGEngagementOp(ctx, call, igEngagementOpSpec{
		toolName:     "ig_delete_media",
		class:        confirm.ClassDestructive,
		accountArg:   parsed.Account,
		dryRun:       parsed.DryRun,
		plannedCalls: []string{fmt.Sprintf("DELETE /%s", parsed.MediaID)},
		intent:       intent,
		preflight: func(pctx context.Context, acct accounts.Account, client instagram.Client) (string, error) {
			eng, ok := client.(instagram.EngagementClient)
			if !ok {
				return "", errs.New(errs.CodeInternal, "instagram client does not implement EngagementClient")
			}
			// Pre-flight GET /{media_id} for human confirmation preview (permalink, media type, untrusted caption).
			target, getErr := eng.GetMediaSummary(pctx, parsed.MediaID)
			if getErr != nil {
				return "", getErr
			}
			prevTarget := &igMediaDeletePreviewTarget{
				ID:        target.ID,
				MediaType: target.MediaType,
				Permalink: target.Permalink,
			}
			if target.Caption != "" {
				u := makeIGUntrustedText(target.Caption)
				prevTarget.Caption = &u
			}
			b, mErr := json.Marshal(igDeleteMediaPreview{
				Platform:    "instagram",
				Action:      "delete_media",
				Account:     acct.Handle,
				MediaID:     parsed.MediaID,
				TargetMedia: prevTarget,
				Destructive: true,
			})
			if mErr != nil {
				return fmt.Sprintf("Permanently delete Instagram media %s as @%s", parsed.MediaID, acct.Handle), nil
			}
			return string(b), nil
		},
		buildResult: func(acct accounts.Account, op domain.Operation, approvalURL, expiresAt string) any {
			res := publish.ParseIGDeleteMediaResult(op)
			return igDeleteMediaOutput{
				OpID:           op.ID,
				Kind:           string(domain.KindIGDeleteMedia),
				Account:        acct.Handle,
				Phase:          string(op.Phase),
				ConfirmChannel: op.ConfirmChannel,
				MediaID:        parsed.MediaID,
				Deleted:        res.Deleted,
				AlreadyAbsent:  res.AlreadyAbsent,
				ApprovalURL:    approvalURL,
				ExpiresAt:      expiresAt,
			}
		},
	})
}

// ---- ig_list_collab_invites (STORY-23-03) --------------------------------------------

type igCollabInviteView struct {
	MediaID            string                  `json:"media_id"`
	MediaOwnerUsername *igCommentTextUntrusted `json:"media_owner_username,omitempty"`
	Caption            *igCommentTextUntrusted `json:"caption,omitempty"`
	MediaURL           string                  `json:"media_url,omitempty"`
}

type igListCollabInvitesOutput struct {
	Invites    []igCollabInviteView `json:"invites"`
	NextCursor string               `json:"next_cursor,omitempty"`
}

func (s *Server) handleIGListCollabInvites(ctx context.Context, call Call) (Reply, error) {
	prelim, err := tools.ParseIGListCollabInvitesArgs(call.Args, "")
	if err != nil {
		return nil, err
	}

	acct, client, _, err := s.resolveIGClient(ctx, "ig_list_collab_invites", prelim.Account)
	if err != nil {
		return nil, err
	}

	parsed, err := tools.ParseIGListCollabInvitesArgs(call.Args, domain.AccountID(acct.ID))
	if err != nil {
		return nil, err
	}

	eng, ok := client.(instagram.EngagementClient)
	if !ok {
		return nil, errs.New(errs.CodeInternal, "instagram client does not implement EngagementClient")
	}

	page, err := eng.ListCollabInvites(ctx, acct.MetaUserID, parsed.Limit, parsed.Cursor)
	if err != nil {
		return nil, s.handleIGCallError(ctx, acct, err)
	}

	invites := make([]igCollabInviteView, 0, len(page.Items))
	for _, inv := range page.Items {
		v := igCollabInviteView{
			MediaID:  inv.MediaID,
			MediaURL: inv.MediaURL,
		}
		if inv.MediaOwnerUsername != "" {
			u := makeIGUntrustedText(inv.MediaOwnerUsername)
			v.MediaOwnerUsername = &u
		}
		if inv.Caption != "" {
			c := makeIGUntrustedText(inv.Caption)
			v.Caption = &c
		}
		invites = append(invites, v)
	}

	nextCursor := ""
	if page.After != "" {
		nextCursor = tools.EncodeIGCursor(domain.AccountID(acct.ID), page.After)
	}

	out := igListCollabInvitesOutput{
		Invites:    invites,
		NextCursor: nextCursor,
	}

	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Instagram collaboration invites (%d):", len(invites))
	for _, inv := range invites {
		_, _ = fmt.Fprintf(&b, "\n- media_id=%s", inv.MediaID)
		if inv.MediaOwnerUsername != nil && inv.MediaOwnerUsername.Text != "" {
			_, _ = fmt.Fprintf(&b, " owner=%s", wrapUntrustedText(inv.MediaOwnerUsername.Text))
		}
		if inv.Caption != nil && inv.Caption.Text != "" {
			_, _ = fmt.Fprintf(&b, " caption=%s", wrapUntrustedText(inv.Caption.Text))
		}
	}
	if nextCursor != "" {
		_, _ = fmt.Fprintf(&b, "\nnext_cursor=%s", nextCursor)
	}

	return Result{
		Text:       b.String(),
		Structured: out,
	}, nil
}

// ---- ig_respond_collab_invite (STORY-23-03) ------------------------------------------

type igCollabRespondPreview struct {
	Platform string `json:"platform"`
	Action   string `json:"action"`
	Account  string `json:"account"`
	MediaID  string `json:"media_id"`
	Accept   bool   `json:"accept"`
}

type igRespondCollabInviteOutput struct {
	OpID           string `json:"op_id"`
	Kind           string `json:"kind,omitempty"`
	Account        string `json:"account,omitempty"`
	Phase          string `json:"phase"`
	ConfirmChannel string `json:"confirm_channel,omitempty"`
	MediaID        string `json:"media_id,omitempty"`
	Accept         bool   `json:"accept"`
	ApprovalURL    string `json:"approval_url,omitempty"`
	ExpiresAt      string `json:"expires_at,omitempty"`
}

func (s *Server) handleIGRespondCollabInvite(ctx context.Context, call Call) (Reply, error) {
	parsed, err := tools.ParseIGRespondCollabInviteArgs(call.Args)
	if err != nil {
		return nil, err
	}

	intent := domain.IGCollabRespond{
		MediaID: parsed.MediaID,
		Accept:  parsed.Accept,
	}

	return s.runIGEngagementOp(ctx, call, igEngagementOpSpec{
		toolName:     "ig_respond_collab_invite",
		class:        confirm.ClassWrite,
		accountArg:   parsed.Account,
		dryRun:       parsed.DryRun,
		plannedCalls: []string{"POST /{ig_user_id}/collaboration_invites"},
		intent:       intent,
		preflight: func(_ context.Context, acct accounts.Account, _ instagram.Client) (string, error) {
			action := "decline_collab_invite"
			if parsed.Accept {
				action = "accept_collab_invite"
			}
			b, mErr := json.Marshal(igCollabRespondPreview{
				Platform: "instagram",
				Action:   action,
				Account:  acct.Handle,
				MediaID:  parsed.MediaID,
				Accept:   parsed.Accept,
			})
			if mErr != nil {
				return fmt.Sprintf("%s for media %s as @%s", action, parsed.MediaID, acct.Handle), nil
			}
			return string(b), nil
		},
		buildResult: func(acct accounts.Account, op domain.Operation, approvalURL, expiresAt string) any {
			return igRespondCollabInviteOutput{
				OpID:           op.ID,
				Kind:           string(domain.KindIGCollabRespond),
				Account:        acct.Handle,
				Phase:          string(op.Phase),
				ConfirmChannel: op.ConfirmChannel,
				MediaID:        parsed.MediaID,
				Accept:         parsed.Accept,
				ApprovalURL:    approvalURL,
				ExpiresAt:      expiresAt,
			}
		},
	})
}
