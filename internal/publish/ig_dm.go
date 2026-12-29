package publish

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram/dmwindow"
	"github.com/salacoste/threads-instagram-mcp/internal/netguard"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

const igDMReconcileTolerance = 60 * time.Second

var igDMMediaValidator atomic.Pointer[netguard.Validator]

// SetIGDMMediaValidator overrides the netguard.Validator used by ValidateIGDMMediaURL
// (intended for tests injecting a deterministic DNS resolver). Passing nil restores
// the default production netguard.NewValidator().
func SetIGDMMediaValidator(v *netguard.Validator) (restore func()) {
	prev := igDMMediaValidator.Swap(v)
	return func() {
		igDMMediaValidator.Store(prev)
	}
}

// ValidateIGDMMediaURL validates an Instagram DM media attachment URL against SSRF rules
// using internal/netguard (STORY-30-01). Rejects non-HTTPS schemes, credentials, localhost,
// loopback, RFC 1918 private networks, link-local, and cloud metadata IPs with
// errs.CodeInvalidArgument or errs.CodePolicyViolation.
func ValidateIGDMMediaURL(ctx context.Context, rawURL string) error {
	v := igDMMediaValidator.Load()
	if v == nil {
		v = netguard.NewValidator()
	}
	return ValidateIGDMMediaURLWith(ctx, v, rawURL)
}

// ValidateIGDMMediaURLWith validates rawURL using the provided netguard.Validator.
func ValidateIGDMMediaURLWith(ctx context.Context, v *netguard.Validator, rawURL string) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return errs.InvalidArgument("media_attachment.url", "media_attachment.url is required")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return errs.InvalidArgument("media_attachment.url", fmt.Sprintf("invalid media_attachment.url: %v", err))
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return errs.New(
			errs.CodePolicyViolation,
			fmt.Sprintf("media_attachment.url scheme %q is blocked by SSRF policy (https required)", u.Scheme),
			errs.WithDetails{"reason": "ssrf_blocked", "field": "media_attachment.url"},
		)
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	if host == "" {
		return errs.InvalidArgument("media_attachment.url", "media_attachment.url must include a host")
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return errs.New(
			errs.CodePolicyViolation,
			"media_attachment.url host localhost is blocked by SSRF policy",
			errs.WithDetails{"reason": "ssrf_blocked", "field": "media_attachment.url"},
		)
	}
	if v == nil {
		v = netguard.NewValidator()
	}
	if checkErr := v.CheckURL(ctx, trimmed); checkErr != nil {
		return errs.New(
			errs.CodePolicyViolation,
			fmt.Sprintf("media_attachment.url blocked by SSRF policy: %v", checkErr),
			errs.WithDetails{"reason": "ssrf_blocked", "field": "media_attachment.url"},
		)
	}
	return nil
}

// MatchIGDMOutbound matches an outbound business DM in msgs with FromID == igUserID,
// exact Text == wantText (no trimming), and timestamp >= publishingAt - 60s
// (STORY-20-05 AC7, NFR-SAFE-2).
func MatchIGDMOutbound(msgs []instagram.DMMessage, igUserID, wantText string, publishingAt time.Time) (instagram.DMMessage, bool) {
	bizID := strings.TrimSpace(igUserID)
	if bizID == "" {
		return instagram.DMMessage{}, false
	}
	cutoff := time.Time{}
	if !publishingAt.IsZero() {
		cutoff = publishingAt.UTC().Add(-igDMReconcileTolerance)
	}
	for _, m := range msgs {
		if strings.TrimSpace(m.FromID) != bizID {
			continue
		}
		if m.Text != wantText {
			continue
		}
		if !cutoff.IsZero() && (m.At.IsZero() || m.At.UTC().Before(cutoff)) {
			continue
		}
		return m, true
	}
	return instagram.DMMessage{}, false
}

func resolveIGMetaUserID(ctx context.Context, accts *accounts.Registry, op domain.Operation, client instagram.Client) (string, error) {
	if accts != nil {
		if acct, err := accts.Get(ctx, op.PrincipalID, op.AccountID); err == nil && strings.TrimSpace(acct.MetaUserID) != "" {
			return strings.TrimSpace(acct.MetaUserID), nil
		}
	}
	me, err := client.Me(ctx)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(me.ID), nil
}

func fetchIGDMConversation(
	ctx context.Context,
	client instagram.Client,
	igUserID, threadID, recipientIGSID string,
) (conv instagram.Conversation, found bool, err error) {
	tid := strings.TrimSpace(threadID)
	if tid != "" {
		c, gErr := client.GetConversation(ctx, tid, 50)
		if gErr != nil {
			return instagram.Conversation{}, false, gErr
		}
		return c, true, nil
	}

	recip := strings.TrimSpace(recipientIGSID)
	if recip == "" {
		return instagram.Conversation{}, false, nil
	}

	after := ""
	for pageNum := 0; pageNum < 20; pageNum++ {
		page, lErr := client.ListConversations(ctx, igUserID, 25, after)
		if lErr != nil {
			return instagram.Conversation{}, false, lErr
		}
		for _, item := range page.Items {
			for _, p := range item.Participants {
				if strings.TrimSpace(p.IGSID) == recip {
					detail, gErr := client.GetConversation(ctx, item.ID, 50)
					if gErr != nil {
						return instagram.Conversation{}, false, gErr
					}
					if len(detail.Participants) == 0 {
						detail.Participants = item.Participants
					}
					return detail, true, nil
				}
			}
		}
		if page.After == "" {
			break
		}
		after = page.After
	}
	return instagram.Conversation{}, false, nil
}

func latestIGDMUserMessageAt(msgs []instagram.DMMessage, igUserID string) time.Time {
	var latest time.Time
	for _, m := range msgs {
		if m.FromID != "" && m.FromID != igUserID {
			if m.At.After(latest) {
				latest = m.At
			}
		}
	}
	return latest
}

func resolveIGDMRecipient(intent domain.IGDMSend, conv instagram.Conversation, igUserID string) string {
	if r := strings.TrimSpace(intent.RecipientIGSID); r != "" {
		return r
	}
	for _, p := range conv.Participants {
		if p.IGSID != "" && p.IGSID != igUserID {
			return p.IGSID
		}
	}
	for _, m := range conv.Messages {
		if m.FromID != "" && m.FromID != igUserID {
			return m.FromID
		}
	}
	return ""
}

func (e *Executor) executeIGDMSend(ctx context.Context, op domain.Operation, intent domain.IGDMSend) (domain.Operation, error) {
	client, err := resolveIGClient(ctx, e.igFactory, e.accounts, op.AccountID)
	if err != nil {
		return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(err), err, "")
	}

	igUserID, err := resolveIGMetaUserID(ctx, e.accounts, op, client)
	if err != nil {
		return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(err), err, "")
	}

	// Re-fetch thread and re-evaluate window at Execute time (STORY-20-05 AC5, NFR-COMP-4).
	// Window may have closed while waiting for human confirmation; never cache the prepare decision.
	conv, found, fetchErr := fetchIGDMConversation(ctx, client, igUserID, intent.ThreadID, intent.RecipientIGSID)
	if fetchErr != nil {
		return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(fetchErr), fetchErr, "")
	}

	var lastUserAt time.Time
	if found {
		lastUserAt = latestIGDMUserMessageAt(conv.Messages, igUserID)
	}
	w := dmwindow.Evaluate(lastUserAt, e.clk.Now())
	dec, decErr := tools.DecideIGDMSend(w, intent.HumanAgent, e.igDMHumanAgentEnabled, intent.Text)
	if decErr != nil {
		return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(decErr), decErr, "")
	}

	recipient := resolveIGDMRecipient(intent, conv, igUserID)
	if recipient == "" {
		bad := errs.InvalidArgument("recipient_igsid", "unable to resolve recipient_igsid for Instagram DM thread")
		return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(bad), bad, "")
	}

	// Invariant I3: persist PUBLISHING via CAS BEFORE calling SendMessage.
	if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
		domain.APPROVED, domain.PUBLISHING,
		store.OpPatch{},
		ops.EventDetail{},
	); err != nil {
		return domain.Operation{}, err
	}

	callCtx, cancel := withClockTimeout(ctx, e.clk, e.publishTimeout)
	msgID, callErr := client.SendMessage(callCtx, igUserID, recipient, intent.Text, dec.Tag)
	cancel()

	if callErr != nil {
		persistCtx := context.WithoutCancel(ctx)
		observeUpstreamError(persistCtx, e.guard, op.AccountID, domain.KindIGDMSend, callErr)

		// Meta-side policy_violation (e.g. race with Meta's clock) -> FAILED, NO retry.
		if de, ok := errs.As(callErr); ok && de.Code == errs.CodePolicyViolation {
			return e.failOp(persistCtx, op, domain.PUBLISHING, opErrorFromErr(callErr), callErr, "")
		}

		if isUnknownOutcome(callErr, callCtx) {
			oe := outcomeUnknownOpError(callErr.Error())
			if err := transitionAndRecord(persistCtx, e.db, e.clk, e.notifier, e.auditHook, op,
				domain.PUBLISHING, domain.OUTCOME_UNKNOWN,
				store.OpPatch{ErrorJSON: encodeOpError(oe)},
				ops.EventDetail{ErrorCode: oe.Code},
			); err != nil {
				return domain.Operation{}, err
			}
			return e.db.Operations().Get(persistCtx, op.ID)
		}

		return e.failOp(persistCtx, op, domain.PUBLISHING, opErrorFromErr(callErr), callErr, "")
	}

	if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
		domain.PUBLISHING, domain.PUBLISHED,
		store.OpPatch{MediaID: msgID},
		ops.EventDetail{MediaID: msgID},
	); err != nil {
		return domain.Operation{}, err
	}
	return e.db.Operations().Get(ctx, op.ID)
}

func (r *Reconciler) reconcileIGDMSendOp(ctx context.Context, op domain.Operation, intent domain.IGDMSend) (domain.Operation, error) {
	persistCtx := context.WithoutCancel(ctx)
	client, err := resolveIGClient(ctx, r.igFactory, r.accounts, op.AccountID)
	if err != nil {
		if isReconcileRetryable(err, ctx) {
			return r.selfLoopReconcile(persistCtx, op, err.Error(), "", "")
		}
		return r.failReconcile(persistCtx, op, opErrorFromErr(err), "")
	}

	igUserID, uErr := resolveIGMetaUserID(ctx, r.accounts, op, client)
	if uErr != nil {
		if isReconcileRetryable(uErr, ctx) {
			return r.selfLoopReconcile(persistCtx, op, uErr.Error(), "", "")
		}
		return r.failReconcile(persistCtx, op, opErrorFromErr(uErr), "")
	}

	readCtx, cancel := withClockTimeout(ctx, r.clk, r.callTimeout)
	conv, found, fetchErr := fetchIGDMConversation(readCtx, client, igUserID, intent.ThreadID, intent.RecipientIGSID)
	cancel()

	if fetchErr != nil {
		observeUpstreamError(persistCtx, r.guard, op.AccountID, domain.KindIGDMSend, fetchErr)
		if isReconcileRetryable(fetchErr, readCtx) {
			return r.selfLoopReconcile(persistCtx, op, fetchErr.Error(), "", "")
		}
		return r.failReconcile(persistCtx, op, opErrorFromErr(fetchErr), "")
	}

	if found {
		publishingAt := r.lookupPublishingTimestamp(persistCtx, op)
		if matched, ok := MatchIGDMOutbound(conv.Messages, igUserID, intent.Text, publishingAt); ok {
			return r.publishReconcile(persistCtx, op, matched.ID, "", "", "", nil)
		}
	}

	// Never send a blind retry of SendMessage (NFR-SAFE-2 / STORY-20-05 AC7).
	if op.Attempts+1 >= r.maxAttempts {
		oe := OpError{
			Code:      string(errs.CodeUpstreamError),
			Kind:      string(errs.CodeUpstreamError),
			Message:   fmt.Sprintf("Instagram DM to %s not found after %d reconcile attempts", intent.RecipientIGSID, r.maxAttempts),
			Hint:      "Check the Instagram DM thread manually before retrying; no duplicate message was sent.",
			Retryable: false,
		}
		return r.failReconcile(persistCtx, op, oe, "")
	}
	return r.selfLoopReconcile(persistCtx, op, "outbound DM not yet visible in conversation messages", "", "")
}

func resolveIGDMRichClient(
	ctx context.Context,
	factory func(ctx context.Context, accountID string) (instagram.Client, error),
	accts *accounts.Registry,
	accountID string,
) (instagram.Client, instagram.DMRichClient, error) {
	client, err := resolveIGClient(ctx, factory, accts, accountID)
	if err != nil {
		return nil, nil, err
	}
	rich, ok := client.(instagram.DMRichClient)
	if !ok {
		return nil, nil, errs.New(errs.CodeInternal, "instagram client does not implement DMRichClient")
	}
	return client, rich, nil
}

func (e *Executor) loadAndVerifyApprovedOp(ctx context.Context, approval confirm.Approval) (domain.Operation, error) {
	if e == nil || e.db == nil || e.clk == nil {
		return domain.Operation{}, errs.New(errs.CodeInternal, "publish executor is not initialized")
	}
	if !approval.Valid() || approval.OpID() == "" || approval.Digest() == "" {
		return domain.Operation{}, errs.New(errs.CodeConfirmationMismatch, "approval is invalid or empty")
	}
	op, err := e.db.Operations().Get(ctx, approval.OpID())
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return domain.Operation{}, errs.New(errs.CodeConfirmationMismatch, "operation not found for approval")
		}
		return domain.Operation{}, fmt.Errorf("publish: load operation %s: %w", approval.OpID(), err)
	}
	if approval.OpID() != op.ID || approval.Digest() != op.PayloadDigest || approval.Principal() != op.PrincipalID {
		return domain.Operation{}, errs.New(errs.CodeConfirmationMismatch, "approval does not match operation digest or principal")
	}
	if op.Phase != domain.APPROVED {
		return domain.Operation{}, errs.New(
			errs.CodeConflict,
			fmt.Sprintf("operation %s is in phase %s and cannot be executed", op.ID, op.Phase),
			errs.WithDetails{"phase": string(op.Phase)},
		)
	}
	return op, nil
}

// ExecuteIGDMSetProfile validates approval (Invariant I2) and executes an approved
// ig_dm_set_profile operation (ice breakers, persistent menu, and/or field clears)
// through the durable FSM and hash-chained audit log (STORY-30-01).
func (e *Executor) ExecuteIGDMSetProfile(ctx context.Context, approval confirm.Approval) (domain.Operation, error) {
	op, err := e.loadAndVerifyApprovedOp(ctx, approval)
	if err != nil {
		return domain.Operation{}, err
	}
	if domain.Kind(op.Kind) != domain.KindIGDMSetProfile {
		return domain.Operation{}, errs.InvalidArgument("kind", fmt.Sprintf("expected %s operation, got %s", domain.KindIGDMSetProfile, op.Kind))
	}

	var intent domain.IGDMSetProfileIntent
	if err := json.Unmarshal([]byte(op.IntentJSON), &intent); err != nil {
		return domain.Operation{}, errs.New(errs.CodeInternal, fmt.Sprintf("publish: decode ig_dm_set_profile intent: %v", err))
	}
	computedDigest, err := domain.PayloadDigest(intent)
	if err != nil || computedDigest != op.PayloadDigest {
		return domain.Operation{}, errs.New(errs.CodeConfirmationMismatch, "operation intent digest mismatch")
	}

	return e.executeIGDMSetProfile(ctx, op, intent)
}

func (e *Executor) executeIGDMSetProfile(ctx context.Context, op domain.Operation, intent domain.IGDMSetProfileIntent) (domain.Operation, error) {
	client, rich, err := resolveIGDMRichClient(ctx, e.igFactory, e.accounts, op.AccountID)
	if err != nil {
		return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(err), err, "")
	}

	dmBase, err := resolveIGMetaUserID(ctx, e.accounts, op, client)
	if err != nil {
		return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(err), err, "")
	}

	// Invariant I3: persist PUBLISHING via CAS BEFORE calling Meta.
	if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
		domain.APPROVED, domain.PUBLISHING,
		store.OpPatch{},
		ops.EventDetail{},
	); err != nil {
		return domain.Operation{}, err
	}

	callCtx, cancel := withClockTimeout(ctx, e.clk, e.publishTimeout)
	defer cancel()

	if len(intent.IceBreakers) > 0 || len(intent.PersistentMenu) > 0 {
		req := instagram.MessengerProfileRequest{}
		if len(intent.IceBreakers) > 0 {
			req.IceBreakers = make([]instagram.IceBreaker, 0, len(intent.IceBreakers))
			for _, ib := range intent.IceBreakers {
				req.IceBreakers = append(req.IceBreakers, instagram.IceBreaker{
					Question: ib.Question,
					Payload:  ib.Payload,
				})
			}
		}
		if len(intent.PersistentMenu) > 0 {
			req.PersistentMenu = make([]instagram.PersistentMenuItem, 0, len(intent.PersistentMenu))
			for _, item := range intent.PersistentMenu {
				req.PersistentMenu = append(req.PersistentMenu, instagram.PersistentMenuItem{
					Type:    item.Type,
					Title:   item.Title,
					Payload: item.Payload,
					URL:     item.URL,
				})
			}
		}
		if callErr := rich.SetMessengerProfile(callCtx, "", dmBase, req); callErr != nil {
			persistCtx := context.WithoutCancel(ctx)
			observeUpstreamError(persistCtx, e.guard, op.AccountID, domain.KindIGDMSetProfile, callErr)
			if isUnknownOutcome(callErr, callCtx) {
				oe := outcomeUnknownOpError(callErr.Error())
				if err := transitionAndRecord(persistCtx, e.db, e.clk, e.notifier, e.auditHook, op,
					domain.PUBLISHING, domain.OUTCOME_UNKNOWN,
					store.OpPatch{ErrorJSON: encodeOpError(oe)},
					ops.EventDetail{ErrorCode: oe.Code},
				); err != nil {
					return domain.Operation{}, err
				}
				return e.db.Operations().Get(persistCtx, op.ID)
			}
			return e.failOp(persistCtx, op, domain.PUBLISHING, opErrorFromErr(callErr), callErr, "")
		}
	}

	if len(intent.Clear) > 0 {
		if callErr := rich.DeleteMessengerProfile(callCtx, "", dmBase, intent.Clear); callErr != nil {
			persistCtx := context.WithoutCancel(ctx)
			observeUpstreamError(persistCtx, e.guard, op.AccountID, domain.KindIGDMSetProfile, callErr)
			if isUnknownOutcome(callErr, callCtx) {
				oe := outcomeUnknownOpError(callErr.Error())
				if err := transitionAndRecord(persistCtx, e.db, e.clk, e.notifier, e.auditHook, op,
					domain.PUBLISHING, domain.OUTCOME_UNKNOWN,
					store.OpPatch{ErrorJSON: encodeOpError(oe)},
					ops.EventDetail{ErrorCode: oe.Code},
				); err != nil {
					return domain.Operation{}, err
				}
				return e.db.Operations().Get(persistCtx, op.ID)
			}
			return e.failOp(persistCtx, op, domain.PUBLISHING, opErrorFromErr(callErr), callErr, "")
		}
	}

	if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
		domain.PUBLISHING, domain.PUBLISHED,
		store.OpPatch{},
		ops.EventDetail{},
	); err != nil {
		return domain.Operation{}, err
	}
	return e.db.Operations().Get(ctx, op.ID)
}

// ExecuteIGDMRichSend validates approval (Invariant I2), enforces SSRF validation on
// media_attachment.url, re-evaluates the 24h/7d DM reply window, and sends a rich
// Instagram DM through the durable FSM and 2/s DM rate limiter (STORY-30-01).
func (e *Executor) ExecuteIGDMRichSend(ctx context.Context, approval confirm.Approval) (domain.Operation, error) {
	op, err := e.loadAndVerifyApprovedOp(ctx, approval)
	if err != nil {
		return domain.Operation{}, err
	}
	if domain.Kind(op.Kind) != domain.KindIGDMSend {
		return domain.Operation{}, errs.InvalidArgument("kind", fmt.Sprintf("expected %s operation, got %s", domain.KindIGDMSend, op.Kind))
	}

	var intent domain.IGDMRichSendIntent
	if err := json.Unmarshal([]byte(op.IntentJSON), &intent); err != nil {
		return domain.Operation{}, errs.New(errs.CodeInternal, fmt.Sprintf("publish: decode ig_dm_send rich intent: %v", err))
	}
	computedDigest, err := domain.PayloadDigest(intent)
	if err != nil || computedDigest != op.PayloadDigest {
		return domain.Operation{}, errs.New(errs.CodeConfirmationMismatch, "operation intent digest mismatch")
	}

	if !intent.HasRichFields() {
		return e.executeIGDMSend(ctx, op, intent.ToBase())
	}
	return e.executeIGDMRichSend(ctx, op, intent)
}

func (e *Executor) executeIGDMRichSend(ctx context.Context, op domain.Operation, intent domain.IGDMRichSendIntent) (domain.Operation, error) {
	// Re-validate media_attachment.url through SSRF guard BEFORE any Meta call (STORY-30-01).
	if intent.MediaAttachment != nil {
		if ssrfErr := ValidateIGDMMediaURL(ctx, intent.MediaAttachment.URL); ssrfErr != nil {
			return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(ssrfErr), ssrfErr, "")
		}
	}

	client, rich, err := resolveIGDMRichClient(ctx, e.igFactory, e.accounts, op.AccountID)
	if err != nil {
		return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(err), err, "")
	}

	igUserID, err := resolveIGMetaUserID(ctx, e.accounts, op, client)
	if err != nil {
		return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(err), err, "")
	}

	// Re-fetch thread and re-evaluate window at Execute time (STORY-20-05 AC5, NFR-COMP-4).
	conv, found, fetchErr := fetchIGDMConversation(ctx, client, igUserID, intent.ThreadID, intent.RecipientIGSID)
	if fetchErr != nil {
		return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(fetchErr), fetchErr, "")
	}

	var lastUserAt time.Time
	if found {
		lastUserAt = latestIGDMUserMessageAt(conv.Messages, igUserID)
	}
	w := dmwindow.Evaluate(lastUserAt, e.clk.Now())
	hasRichBody := intent.MediaAttachment != nil || intent.Reaction != nil
	dec, decErr := tools.DecideIGDMRichSend(w, intent.HumanAgent, e.igDMHumanAgentEnabled, intent.Text, hasRichBody)
	if decErr != nil {
		return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(decErr), decErr, "")
	}

	recipient := resolveIGDMRecipient(intent.ToBase(), conv, igUserID)
	if recipient == "" {
		bad := errs.InvalidArgument("recipient_igsid", "unable to resolve recipient_igsid for Instagram DM thread")
		return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(bad), bad, "")
	}

	// Invariant I3: persist PUBLISHING via CAS BEFORE calling SendRichDM.
	if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
		domain.APPROVED, domain.PUBLISHING,
		store.OpPatch{},
		ops.EventDetail{},
	); err != nil {
		return domain.Operation{}, err
	}

	req := instagram.RichDMRequest{
		RecipientIGSID: recipient,
		Text:           intent.Text,
		Tag:            dec.Tag,
		ReplyToMID:     intent.ReplyToMID,
	}
	if len(intent.QuickReplies) > 0 {
		req.QuickReplies = make([]instagram.QuickReply, 0, len(intent.QuickReplies))
		for _, qr := range intent.QuickReplies {
			req.QuickReplies = append(req.QuickReplies, instagram.QuickReply{
				Title:   qr.Title,
				Payload: qr.Payload,
			})
		}
	}
	if intent.Reaction != nil {
		req.Reaction = &instagram.DMReaction{
			Action: intent.Reaction.Action,
			MID:    intent.Reaction.MID,
			Emoji:  intent.Reaction.Emoji,
		}
	}
	if intent.MediaAttachment != nil {
		req.MediaAttachment = &instagram.DMMediaAttachment{
			Type: intent.MediaAttachment.Type,
			URL:  intent.MediaAttachment.URL,
		}
	}

	callCtx, cancel := withClockTimeout(ctx, e.clk, e.publishTimeout)
	res, callErr := rich.SendRichDM(callCtx, "", igUserID, req)
	cancel()

	if callErr != nil {
		persistCtx := context.WithoutCancel(ctx)
		observeUpstreamError(persistCtx, e.guard, op.AccountID, domain.KindIGDMSend, callErr)

		if de, ok := errs.As(callErr); ok && de.Code == errs.CodePolicyViolation {
			return e.failOp(persistCtx, op, domain.PUBLISHING, opErrorFromErr(callErr), callErr, "")
		}

		if isUnknownOutcome(callErr, callCtx) {
			oe := outcomeUnknownOpError(callErr.Error())
			if err := transitionAndRecord(persistCtx, e.db, e.clk, e.notifier, e.auditHook, op,
				domain.PUBLISHING, domain.OUTCOME_UNKNOWN,
				store.OpPatch{ErrorJSON: encodeOpError(oe)},
				ops.EventDetail{ErrorCode: oe.Code},
			); err != nil {
				return domain.Operation{}, err
			}
			return e.db.Operations().Get(persistCtx, op.ID)
		}

		return e.failOp(persistCtx, op, domain.PUBLISHING, opErrorFromErr(callErr), callErr, "")
	}

	if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
		domain.PUBLISHING, domain.PUBLISHED,
		store.OpPatch{MediaID: res.MessageID},
		ops.EventDetail{MediaID: res.MessageID},
	); err != nil {
		return domain.Operation{}, err
	}
	return e.db.Operations().Get(ctx, op.ID)
}
