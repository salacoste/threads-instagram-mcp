package publish

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram/dmwindow"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

const igDMReconcileTolerance = 60 * time.Second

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
