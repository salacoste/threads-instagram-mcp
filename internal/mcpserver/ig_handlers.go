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
	"github.com/salacoste/threads-instagram-mcp/internal/media"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

func (s *Server) resolveIGClient(
	ctx context.Context,
	toolName string,
	accountArg string,
) (accounts.Account, instagram.Client, instagram.Profile, error) {
	return s.resolveIGClientFor(ctx, callMetaFrom(ctx).principal, toolName, accountArg)
}

func (s *Server) resolveIGClientFor(
	ctx context.Context,
	principal string,
	toolName string,
	accountArg string,
) (accounts.Account, instagram.Client, instagram.Profile, error) {
	if s.opts.Accounts == nil {
		return accounts.Account{}, nil, instagram.Profile{}, errs.New(errs.CodeUnavailable, "accounts registry is not configured")
	}
	ref, err := s.opts.Accounts.ResolveInstagram(ctx, principal, accountArg)
	if err != nil {
		return accounts.Account{}, nil, instagram.Profile{}, err
	}
	acct, err := s.opts.Accounts.Get(ctx, principal, ref.ID)
	if err != nil {
		return accounts.Account{}, nil, instagram.Profile{}, err
	}

	// Enforce per-profile tool availability BEFORE any Meta API call (STORY-16-03 AC6).
	avail := tools.IGAvailability(domain.AuthProfile(acct.AuthProfile), acct.Scopes)
	if a, ok := avail[toolName]; ok && !a.Available {
		code := a.Reason
		if code == "" {
			code = errs.CodeMissingScope
		}
		return accounts.Account{}, nil, instagram.Profile{}, errs.New(
			code,
			fmt.Sprintf("tool %s is unavailable for Instagram account @%s (%s)", toolName, acct.Handle, acct.AuthProfile),
			errs.WithDetails{
				"tool":         toolName,
				"account":      acct.Handle,
				"auth_profile": acct.AuthProfile,
			},
			errs.WithHint(a.Hint),
		)
	}

	client, prof, err := s.opts.Accounts.IGClient(ctx, domain.AccountID(acct.ID))
	if err != nil {
		return accounts.Account{}, nil, instagram.Profile{}, err
	}
	return acct, client, prof, nil
}

func (s *Server) handleIGCallError(ctx context.Context, acct accounts.Account, err error) error {
	if err == nil {
		return nil
	}
	if e, ok := errs.As(err); ok && e.Code == errs.CodeReauthRequired && s.opts.Accounts != nil {
		_ = s.opts.Accounts.SetStatus(ctx, acct.PrincipalID, acct.ID, accounts.StatusReauthRequired)
	}
	return err
}

// ---- ig_me ---------------------------------------------------------------------------

type igMeArgs struct {
	Account string `json:"account"`
}

type igMeOutput struct {
	ID             string `json:"id"`
	Username       string `json:"username"`
	Name           string `json:"name,omitempty"`
	AccountType    string `json:"account_type"`
	FollowersCount int    `json:"followers_count"`
	MediaCount     int    `json:"media_count"`
	AuthProfile    string `json:"auth_profile"`
}

func (s *Server) handleIGMe(ctx context.Context, call Call) (Reply, error) {
	var args igMeArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}

	acct, client, prof, err := s.resolveIGClient(ctx, "ig_me", args.Account)
	if err != nil {
		return nil, err
	}

	me, err := client.Me(ctx)
	if err != nil {
		return nil, s.handleIGCallError(ctx, acct, err)
	}

	out := igMeOutput{
		ID:             me.ID,
		Username:       me.Username,
		Name:           me.Name,
		AccountType:    me.AccountType,
		FollowersCount: me.FollowersCount,
		MediaCount:     me.MediaCount,
		AuthProfile:    string(prof.Name),
	}

	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Instagram @%s (id=%s, type=%s, profile=%s, followers=%d, media=%d)",
		me.Username, me.ID, me.AccountType, prof.Name, me.FollowersCount, me.MediaCount)
	if me.Name != "" {
		_, _ = fmt.Fprintf(&b, "\nname: %s", wrapUntrustedText(me.Name))
	}

	return Result{
		Text:       b.String(),
		Structured: out,
	}, nil
}

// ---- ig_list_media -------------------------------------------------------------------

type igCaptionUntrusted struct {
	Untrusted bool   `json:"untrusted"`
	Source    string `json:"source"`
	Notice    string `json:"notice"`
	Text      string `json:"text,omitempty"`
}

type igMediaItemView struct {
	ID               string              `json:"id"`
	MediaType        string              `json:"media_type"`
	MediaProductType string              `json:"media_product_type,omitempty"`
	Caption          *igCaptionUntrusted `json:"caption,omitempty"`
	Permalink        string              `json:"permalink,omitempty"`
	Timestamp        string              `json:"timestamp,omitempty"`
	MediaURL         string              `json:"media_url,omitempty"`
	ThumbnailURL     string              `json:"thumbnail_url,omitempty"`
	ChildrenCount    int                 `json:"children_count,omitempty"`
}

type igListMediaOutput struct {
	Items      []igMediaItemView `json:"items"`
	NextCursor string            `json:"next_cursor,omitempty"`
}

func (s *Server) handleIGListMedia(ctx context.Context, call Call) (Reply, error) {
	// Parse once without account binding to catch limit / malformed cursor early with zero Meta calls.
	prelim, err := tools.ParseIGListMediaArgs(call.Args, "")
	if err != nil {
		return nil, err
	}

	acct, client, _, err := s.resolveIGClient(ctx, "ig_list_media", prelim.Account)
	if err != nil {
		return nil, err
	}

	// Re-validate cursor against the resolved account ID to reject foreign-account cursors.
	parsed, err := tools.ParseIGListMediaArgs(call.Args, domain.AccountID(acct.ID))
	if err != nil {
		return nil, err
	}

	page, err := client.ListMedia(ctx, parsed.Limit, parsed.Cursor)
	if err != nil {
		return nil, s.handleIGCallError(ctx, acct, err)
	}

	items := make([]igMediaItemView, 0, len(page.Items))
	for _, m := range page.Items {
		item := igMediaItemView{
			ID:               m.ID,
			MediaType:        m.MediaType,
			MediaProductType: m.MediaProductType,
			Permalink:        m.Permalink,
			MediaURL:         m.MediaURL,
			ThumbnailURL:     m.ThumbnailURL,
			ChildrenCount:    m.ChildrenCount,
		}
		if !m.Timestamp.IsZero() {
			item.Timestamp = m.Timestamp.UTC().Format(time.RFC3339)
		}
		if m.Caption != "" {
			item.Caption = &igCaptionUntrusted{
				Untrusted: true,
				Source:    untrustedSource,
				Notice:    untrustedNotice,
				Text:      m.Caption,
			}
		}
		items = append(items, item)
	}

	nextCursor := ""
	if page.After != "" {
		nextCursor = tools.EncodeIGCursor(domain.AccountID(acct.ID), page.After)
	}

	out := igListMediaOutput{
		Items:      items,
		NextCursor: nextCursor,
	}

	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Instagram media (%d):", len(items))
	for _, it := range items {
		_, _ = fmt.Fprintf(&b, "\n- id=%s type=%s", it.ID, it.MediaType)
		if it.Timestamp != "" {
			_, _ = fmt.Fprintf(&b, " at=%s", it.Timestamp)
		}
		if it.Permalink != "" {
			_, _ = fmt.Fprintf(&b, " permalink=%s", it.Permalink)
		}
		if it.Caption != nil && it.Caption.Text != "" {
			_, _ = fmt.Fprintf(&b, " caption=%s", wrapUntrustedText(it.Caption.Text))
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

// ---- ig_get_quota --------------------------------------------------------------------

type igGetQuotaArgs struct {
	Account string `json:"account"`
}

type igGetQuotaOutput struct {
	Bucket        string  `json:"bucket"`
	Limit         int     `json:"limit"`
	WindowSeconds int     `json:"window_seconds"`
	Used          int     `json:"used"`
	Reserved      int     `json:"reserved"`
	Remaining     int     `json:"remaining"`
	ResetsAt      *string `json:"resets_at"`
	Source        string  `json:"source"`
	FetchedAt     string  `json:"fetched_at"`
}

func (s *Server) buildIGQuotaOutput(ctx context.Context, principal, accountArg string) (igGetQuotaOutput, error) {
	acct, client, _, err := s.resolveIGClientFor(ctx, principal, "ig_get_quota", accountArg)
	if err != nil {
		return igGetQuotaOutput{}, err
	}

	if s.opts.Guard != nil {
		st, gErr := s.opts.Guard.IGQuota(ctx, acct.ID)
		if gErr != nil {
			return igGetQuotaOutput{}, s.handleIGCallError(ctx, acct, gErr)
		}
		return igGetQuotaOutput{
			Bucket:        string(st.Bucket),
			Limit:         st.Limit,
			WindowSeconds: st.WindowSeconds,
			Used:          st.Used,
			Reserved:      st.Reserved,
			Remaining:     st.Remaining,
			ResetsAt:      formatOptionalTime(st.ResetsAt),
			Source:        st.Source,
			FetchedAt:     st.FetchedAt.UTC().Format(time.RFC3339),
		}, nil
	}

	lim, err := client.PublishingLimit(ctx)
	if err != nil {
		return igGetQuotaOutput{}, s.handleIGCallError(ctx, acct, err)
	}
	remaining := lim.Total - lim.Used
	if remaining < 0 {
		remaining = 0
	}
	fetchedAt := lim.FetchedAt
	if fetchedAt.IsZero() {
		fetchedAt = s.now()
	}
	return igGetQuotaOutput{
		Bucket:        string(domain.BucketIGPosts),
		Limit:         lim.Total,
		WindowSeconds: int(lim.Window.Seconds()),
		Used:          lim.Used,
		Reserved:      0,
		Remaining:     remaining,
		ResetsAt:      nil,
		Source:        "api",
		FetchedAt:     fetchedAt.UTC().Format(time.RFC3339),
	}, nil
}

func (s *Server) handleIGGetQuota(ctx context.Context, call Call) (Reply, error) {
	var args igGetQuotaArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}
	principal := callMetaFrom(ctx).principal
	out, err := s.buildIGQuotaOutput(ctx, principal, args.Account)
	if err != nil {
		return nil, err
	}
	return Result{Structured: out}, nil
}

// ---- ig_publish (STORY-16-06) --------------------------------------------------------

type igPublishPeekArgs struct {
	Account string `json:"account"`
}

type igPublishOutput struct {
	OpID           string `json:"op_id"`
	Kind           string `json:"kind,omitempty"`
	Account        string `json:"account,omitempty"`
	Phase          string `json:"phase"`
	ConfirmChannel string `json:"confirm_channel,omitempty"`
	MediaID        string `json:"media_id,omitempty"`
	Permalink      string `json:"permalink,omitempty"`
	ApprovalURL    string `json:"approval_url,omitempty"`
	ExpiresAt      string `json:"expires_at,omitempty"`
}

type igPreviewItem struct {
	MediaID string `json:"media_id,omitempty"`
	URL     string `json:"url,omitempty"`
	Kind    string `json:"kind,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
	Width   int    `json:"width,omitempty"`
	Height  int    `json:"height,omitempty"`
}

type igPreview struct {
	Platform    string          `json:"platform"`
	Account     string          `json:"account,omitempty"`
	Kind        string          `json:"kind"`
	Caption     string          `json:"caption,omitempty"`
	AltText     string          `json:"alt_text,omitempty"`
	ShareToFeed *bool           `json:"share_to_feed,omitempty"`
	Cover       *igPreviewItem  `json:"cover,omitempty"`
	Items       []igPreviewItem `json:"items"`
}

func (s *Server) buildIGPreviewItem(ctx context.Context, principal string, ref domain.MediaRef) igPreviewItem {
	pi := igPreviewItem{
		MediaID: ref.StagedID,
		URL:     ref.URL,
		Kind:    string(ref.Kind),
		SHA256:  ref.SHA256,
	}
	if ref.StagedID != "" && s.opts.Stager != nil {
		if sm, err := s.opts.Stager.Get(ctx, principal, ref.StagedID); err == nil {
			if pi.SHA256 == "" {
				pi.SHA256 = sm.SHA256
			}
			pi.Width = sm.Width
			pi.Height = sm.Height
		}
	}
	return pi
}

func (s *Server) buildIGPreview(ctx context.Context, principal string, acct accounts.Account, intent domain.IGPostIntent) string {
	items := make([]igPreviewItem, 0, len(intent.Items))
	for _, ref := range intent.Items {
		items = append(items, s.buildIGPreviewItem(ctx, principal, ref))
	}
	var cover *igPreviewItem
	if intent.Cover != nil {
		c := s.buildIGPreviewItem(ctx, principal, *intent.Cover)
		cover = &c
	}
	b, err := json.Marshal(igPreview{
		Platform:    "instagram",
		Account:     acct.Handle,
		Kind:        string(intent.IGKind),
		Caption:     intent.Caption,
		AltText:     intent.AltText,
		ShareToFeed: intent.ShareToFeed,
		Cover:       cover,
		Items:       items,
	})
	if err != nil {
		return fmt.Sprintf("Publish Instagram %s as @%s", intent.IGKind, acct.Handle)
	}
	return string(b)
}

func collectIGIntentStagedIDs(intent domain.IGPostIntent) []string {
	ids := collectMediaStagedIDs(intent.Items)
	if intent.Cover != nil && strings.TrimSpace(intent.Cover.StagedID) != "" {
		ids = append(ids, strings.TrimSpace(intent.Cover.StagedID))
	}
	return ids
}

func (s *Server) handleIGPublish(ctx context.Context, call Call) (Reply, error) {
	var peek igPublishPeekArgs
	if len(call.Args) > 0 && string(call.Args) != "null" {
		_ = json.Unmarshal(call.Args, &peek)
	}

	// Per-profile & scope availability check runs BEFORE any Meta call or media probe (STORY-16-03 AC6).
	acct, _, _, err := s.resolveIGClient(ctx, "ig_publish", peek.Account)
	if err != nil {
		return nil, err
	}

	meta := callMetaFrom(ctx)
	principal := meta.principal

	var lookup media.Lookup
	if s.opts.Stager != nil {
		lookup = s.opts.Stager.LookupFor(ctx, principal)
	}

	// Validate arguments and JPEG-only constraint BEFORE quota, operation creation, upload, or Meta calls (STORY-16-06 AC3, AC4).
	intent, err := tools.ParseIGPublish(call.Args, lookup)
	if err != nil {
		return nil, err
	}

	if s.opts.Ops == nil || s.opts.Gate == nil {
		return nil, errs.New(errs.CodeUnavailable, "publishing confirmation services are not configured")
	}

	digest, err := domain.PayloadDigest(intent)
	if err != nil {
		return nil, errs.InvalidArgument("arguments", err.Error())
	}

	isRoundTwo := call.Responses != nil || call.State != ""
	now := s.now()
	gateIn := confirm.GateInput{
		Class:           confirm.ClassWrite,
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

		preview := s.buildIGPreview(ctx, principal, acct, intent)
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

		// Reserve ig_posts quota bound to op.ID (uses fresh snapshot without Meta call when available).
		if err := s.reserveOpQuota(ctx, acct.ID, op.ID, intent, 1); err != nil {
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "quota_reserve_failed")
			s.releaseOpQuota(ctx, op.ID, intent)
			return nil, err
		}

		// Attach staged media items (including optional cover_media_id) to op.ID so they cannot be released while active.
		if err := s.attachStagedMedia(ctx, principal, op.ID, collectIGIntentStagedIDs(intent)); err != nil {
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "media_attach_failed")
			s.releaseOpQuota(ctx, op.ID, intent)
			return nil, err
		}

		gateIn.Op = confirm.OpMeta{
			ID:        op.ID,
			Digest:    op.PayloadDigest,
			Principal: op.PrincipalID,
			Preview:   op.PreviewText,
			ExpiresAt: op.ExpiresAt,
		}
		dec := s.opts.Gate.Decide(gateIn)
		s.recordGateAudit(ctx, principal, ops.ActorAgent, op.ID, dec)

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
					s.releaseOpQuota(ctx, op.ID, intent)
					return nil, linkErr
				}
				expStr := expiresAt.UTC().Format(time.RFC3339)
				out := igPublishOutput{
					OpID:           op.ID,
					Kind:           string(intent.IGKind),
					Account:        acct.Handle,
					Phase:          string(op.Phase),
					ConfirmChannel: string(confirm.ChannelApprovalLink),
					ApprovalURL:    approvalURL,
					ExpiresAt:      expStr,
				}
				return Result{
					Text: fmt.Sprintf("Human approval required. Open this link to review and approve operation %s (expires %s): %s\nPoll operation_get or subscribe to %s for updates.", op.ID, expStr, approvalURL, ops.OperationResourceURI(op.ID)),
					Structured: out,
				}, nil
			}
			if d.Channel == confirm.ChannelToolCode {
				s.rememberOpMeta(op)
				reqRes, codeErr := s.opts.Ops.RequestCode(ctx, principal, op.ID, confirm.Mode(s.opts.Config.Mode), s.opts.ToolCodeEnabled)
				if codeErr != nil {
					s.forgetOpMeta(op.ID)
					_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "tool_code_failed")
					s.releaseOpQuota(ctx, op.ID, intent)
					return nil, codeErr
				}
				return Result{
					Text: reqRes.Instruction,
					Structured: igPublishOutput{
						OpID:           reqRes.OpID,
						Kind:           string(intent.IGKind),
						Account:        acct.Handle,
						Phase:          string(reqRes.Phase),
						ConfirmChannel: reqRes.Channel,
					},
				}, nil
			}
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "confirmation_channel_unavailable")
			s.releaseOpQuota(ctx, op.ID, intent)
			return nil, errs.New(
				errs.CodeConfirmationDenied,
				"no_confirmation_channel",
				errs.WithDetails{"reason": "no_confirmation_channel"},
				errs.WithHint("approval_link is not configured; use an MCP client with MRTR or elicitation form support"),
			)
		case confirm.Deny:
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, d.Reason)
			s.releaseOpQuota(ctx, op.ID, intent)
			return nil, d.Err()
		case confirm.Proceed:
			return s.finishIGPublish(ctx, acct, intent, d.Approval)
		default:
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "unexpected_gate_decision")
			s.releaseOpQuota(ctx, op.ID, intent)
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
	s.recordGateAudit(ctx, principal, ops.HumanActor(principal), opID, dec)

	switch d := dec.(type) {
	case confirm.Proceed:
		return s.finishIGPublish(ctx, acct, intent, d.Approval)
	case confirm.Deny:
		if d.Reason == "rejected_by_human" {
			rejOp, rejErr := s.opts.Ops.Reject(ctx, opID, principal)
			if rejErr != nil {
				return nil, rejErr
			}
			s.releaseOpQuota(ctx, opID, intent)
			s.notifyResourceUpdated(ctx, ops.OperationResourceURI(rejOp.ID))
			return Result{
				Structured: igPublishOutput{
					OpID:    rejOp.ID,
					Kind:    string(intent.IGKind),
					Account: acct.Handle,
					Phase:   string(rejOp.Phase),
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

func (s *Server) finishIGPublish(ctx context.Context, acct accounts.Account, intent domain.IGPostIntent, approval confirm.Approval) (Reply, error) {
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
		Structured: igPublishOutput{
			OpID:           finalOp.ID,
			Kind:           string(intent.IGKind),
			Account:        acct.Handle,
			Phase:          string(finalOp.Phase),
			ConfirmChannel: finalOp.ConfirmChannel,
			MediaID:        finalOp.MediaID,
			Permalink:      finalOp.Permalink,
		},
	}, nil
}
