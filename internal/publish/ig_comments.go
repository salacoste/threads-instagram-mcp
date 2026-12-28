package publish

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const igReplyReconcileTolerance = 60 * time.Second

// IGCommentDeleteResult stores optional delete outcome metadata in operations.container_ids_json.
type IGCommentDeleteResult struct {
	AlreadyAbsent bool `json:"already_absent,omitempty"`
}

// ParseIGCommentDeleteResult decodes IGCommentDeleteResult from op.ContainerIDsJSON.
func ParseIGCommentDeleteResult(op domain.Operation) IGCommentDeleteResult {
	raw := strings.TrimSpace(op.ContainerIDsJSON)
	if raw == "" {
		return IGCommentDeleteResult{}
	}
	var res IGCommentDeleteResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return IGCommentDeleteResult{}
	}
	return res
}

// MatchIGReply matches a committed Instagram comment reply in replies belonging to
// accountHandle with exact text equality (no whitespace trimming) and timestamp >= publishingAt - 60s
// (STORY-17-02 AC5).
func MatchIGReply(replies []instagram.Comment, accountHandle, wantText string, publishingAt time.Time) (instagram.Comment, bool) {
	wantUser := strings.TrimPrefix(strings.TrimSpace(accountHandle), "@")
	if wantUser == "" {
		return instagram.Comment{}, false
	}
	cutoff := time.Time{}
	if !publishingAt.IsZero() {
		cutoff = publishingAt.UTC().Add(-igReplyReconcileTolerance)
	}
	for _, r := range replies {
		if !strings.EqualFold(strings.TrimSpace(r.Username), wantUser) {
			continue
		}
		if r.Text != wantText {
			continue
		}
		if !cutoff.IsZero() && (r.Timestamp.IsZero() || r.Timestamp.UTC().Before(cutoff)) {
			continue
		}
		return r, true
	}
	return instagram.Comment{}, false
}

func resolveIGClient(
	ctx context.Context,
	factory func(ctx context.Context, accountID string) (instagram.Client, error),
	accts *accounts.Registry,
	accountID string,
) (instagram.Client, error) {
	switch {
	case factory != nil:
		return factory(ctx, accountID)
	case accts != nil:
		client, _, err := accts.IGClient(ctx, domain.AccountID(accountID))
		return client, err
	default:
		return nil, errs.New(errs.CodeInternal, "instagram client is not configured")
	}
}

func (e *Executor) executeIGCommentReply(ctx context.Context, op domain.Operation, intent domain.IGCommentReply) (domain.Operation, error) {
	client, err := resolveIGClient(ctx, e.igFactory, e.accounts, op.AccountID)
	if err != nil {
		return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(err), err, "")
	}

	// Invariant I3: persist PUBLISHING via CAS BEFORE calling ReplyComment.
	if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
		domain.APPROVED, domain.PUBLISHING,
		store.OpPatch{},
		ops.EventDetail{},
	); err != nil {
		return domain.Operation{}, err
	}

	callCtx, cancel := withClockTimeout(ctx, e.clk, e.publishTimeout)
	replyID, callErr := client.ReplyComment(callCtx, intent.CommentID, intent.Text)
	cancel()

	if callErr != nil {
		persistCtx := context.WithoutCancel(ctx)
		observeUpstreamError(persistCtx, e.guard, op.AccountID, domain.KindIGCommentReply, callErr)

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
		store.OpPatch{MediaID: replyID},
		ops.EventDetail{MediaID: replyID},
	); err != nil {
		return domain.Operation{}, err
	}
	return e.db.Operations().Get(ctx, op.ID)
}

func (e *Executor) executeIGCommentHide(ctx context.Context, op domain.Operation, intent domain.IGCommentHide) (domain.Operation, error) {
	client, err := resolveIGClient(ctx, e.igFactory, e.accounts, op.AccountID)
	if err != nil {
		return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(err), err, "")
	}

	// Invariant I3: persist PUBLISHING via CAS BEFORE calling HideComment.
	if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
		domain.APPROVED, domain.PUBLISHING,
		store.OpPatch{},
		ops.EventDetail{},
	); err != nil {
		return domain.Operation{}, err
	}

	callCtx, cancel := withClockTimeout(ctx, e.clk, e.publishTimeout)
	callErr := client.HideComment(callCtx, intent.CommentID, intent.Hide)
	cancel()

	if callErr != nil {
		persistCtx := context.WithoutCancel(ctx)
		observeUpstreamError(persistCtx, e.guard, op.AccountID, domain.KindIGCommentHide, callErr)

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
		store.OpPatch{MediaID: intent.CommentID},
		ops.EventDetail{MediaID: intent.CommentID},
	); err != nil {
		return domain.Operation{}, err
	}
	return e.db.Operations().Get(ctx, op.ID)
}

func (e *Executor) executeIGCommentDelete(ctx context.Context, op domain.Operation, intent domain.IGCommentDelete) (domain.Operation, error) {
	client, err := resolveIGClient(ctx, e.igFactory, e.accounts, op.AccountID)
	if err != nil {
		return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(err), err, "")
	}

	// Invariant I3: persist PUBLISHING via CAS BEFORE calling DeleteComment.
	if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
		domain.APPROVED, domain.PUBLISHING,
		store.OpPatch{},
		ops.EventDetail{},
	); err != nil {
		return domain.Operation{}, err
	}

	callCtx, cancel := withClockTimeout(ctx, e.clk, e.publishTimeout)
	callErr := client.DeleteComment(callCtx, intent.CommentID)
	cancel()

	if callErr != nil {
		persistCtx := context.WithoutCancel(ctx)
		if de, ok := errs.As(callErr); ok && de.Code == errs.CodeNotFound {
			// Comment was already deleted before execution -> success with already_absent: true (STORY-17-03 AC5).
			resJSON := encodeJSON(IGCommentDeleteResult{AlreadyAbsent: true})
			if err := transitionAndRecord(persistCtx, e.db, e.clk, e.notifier, e.auditHook, op,
				domain.PUBLISHING, domain.PUBLISHED,
				store.OpPatch{MediaID: intent.CommentID, ContainerIDsJSON: resJSON},
				ops.EventDetail{MediaID: intent.CommentID, Reason: "already_absent"},
			); err != nil {
				return domain.Operation{}, err
			}
			return e.db.Operations().Get(persistCtx, op.ID)
		}

		observeUpstreamError(persistCtx, e.guard, op.AccountID, domain.KindIGCommentDelete, callErr)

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
		store.OpPatch{MediaID: intent.CommentID},
		ops.EventDetail{MediaID: intent.CommentID},
	); err != nil {
		return domain.Operation{}, err
	}
	return e.db.Operations().Get(ctx, op.ID)
}

// ---- IG Comment Reconcilers ----------------------------------------------------------

func (r *Reconciler) resolveIGAccountHandle(ctx context.Context, op domain.Operation, client instagram.Client) (string, error) {
	if r.accounts != nil {
		if acct, err := r.accounts.Get(ctx, op.PrincipalID, op.AccountID); err == nil && strings.TrimSpace(acct.Handle) != "" {
			return strings.TrimSpace(acct.Handle), nil
		}
	}
	meCtx, cancel := withClockTimeout(ctx, r.clk, r.callTimeout)
	me, err := client.Me(meCtx)
	cancel()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(me.Username), nil
}

func (r *Reconciler) reconcileIGCommentReplyOp(ctx context.Context, op domain.Operation, intent domain.IGCommentReply) (domain.Operation, error) {
	persistCtx := context.WithoutCancel(ctx)
	client, err := resolveIGClient(ctx, r.igFactory, r.accounts, op.AccountID)
	if err != nil {
		if isReconcileRetryable(err, ctx) {
			return r.selfLoopReconcile(persistCtx, op, err.Error(), "", "")
		}
		return r.failReconcile(persistCtx, op, opErrorFromErr(err), "")
	}

	handle, hErr := r.resolveIGAccountHandle(ctx, op, client)
	if hErr != nil {
		if isReconcileRetryable(hErr, ctx) {
			return r.selfLoopReconcile(persistCtx, op, hErr.Error(), "", "")
		}
		return r.failReconcile(persistCtx, op, opErrorFromErr(hErr), "")
	}

	listCtx, cancel := withClockTimeout(ctx, r.clk, r.callTimeout)
	replies, listErr := client.ListReplies(listCtx, intent.CommentID)
	cancel()

	if listErr != nil {
		observeUpstreamError(persistCtx, r.guard, op.AccountID, domain.KindIGCommentReply, listErr)
		if isReconcileRetryable(listErr, listCtx) {
			return r.selfLoopReconcile(persistCtx, op, listErr.Error(), "", "")
		}
		return r.failReconcile(persistCtx, op, opErrorFromErr(listErr), "")
	}

	publishingAt := r.lookupPublishingTimestamp(persistCtx, op)
	if matched, ok := MatchIGReply(replies, handle, intent.Text, publishingAt); ok {
		return r.publishReconcile(persistCtx, op, matched.ID, "", "", "", nil)
	}

	// Never send a blind retry of ReplyComment (NFR-SAFE-2 / STORY-17-02 AC5).
	if op.Attempts+1 >= r.maxAttempts {
		oe := OpError{
			Code:      string(errs.CodeUpstreamError),
			Kind:      string(errs.CodeUpstreamError),
			Message:   fmt.Sprintf("Instagram reply to %s not found after %d reconcile attempts", intent.CommentID, r.maxAttempts),
			Hint:      "Check Instagram manually to verify whether the reply was posted before retrying.",
			Retryable: false,
		}
		return r.failReconcile(persistCtx, op, oe, "")
	}
	return r.selfLoopReconcile(persistCtx, op, "reply not yet visible in ListReplies", "", "")
}

func (r *Reconciler) reconcileIGCommentHideOp(ctx context.Context, op domain.Operation, intent domain.IGCommentHide) (domain.Operation, error) {
	persistCtx := context.WithoutCancel(ctx)
	client, err := resolveIGClient(ctx, r.igFactory, r.accounts, op.AccountID)
	if err != nil {
		if isReconcileRetryable(err, ctx) {
			return r.selfLoopReconcile(persistCtx, op, err.Error(), "", "")
		}
		return r.failReconcile(persistCtx, op, opErrorFromErr(err), "")
	}

	readCtx, cancel := withClockTimeout(ctx, r.clk, r.callTimeout)
	cm, getErr := client.GetComment(readCtx, intent.CommentID)
	cancel()

	if getErr != nil {
		observeUpstreamError(persistCtx, r.guard, op.AccountID, domain.KindIGCommentHide, getErr)
		if isReconcileRetryable(getErr, readCtx) {
			return r.selfLoopReconcile(persistCtx, op, getErr.Error(), "", "")
		}
		return r.failReconcile(persistCtx, op, opErrorFromErr(getErr), "")
	}

	if cm.Hidden == intent.Hide {
		return r.publishReconcile(persistCtx, op, intent.CommentID, "", "", "", nil)
	}

	// Hide/unhide is idempotent at Meta; if state does not match yet, re-send once.
	retryCtx, retryCancel := withClockTimeout(ctx, r.clk, r.callTimeout)
	hideErr := client.HideComment(retryCtx, intent.CommentID, intent.Hide)
	retryCancel()

	if hideErr != nil {
		observeUpstreamError(persistCtx, r.guard, op.AccountID, domain.KindIGCommentHide, hideErr)
		if isReconcileRetryable(hideErr, retryCtx) {
			return r.selfLoopReconcile(persistCtx, op, hideErr.Error(), "", "")
		}
		return r.failReconcile(persistCtx, op, opErrorFromErr(hideErr), "")
	}
	return r.publishReconcile(persistCtx, op, intent.CommentID, "", "", "", nil)
}

func (r *Reconciler) reconcileIGCommentDeleteOp(ctx context.Context, op domain.Operation, intent domain.IGCommentDelete) (domain.Operation, error) {
	persistCtx := context.WithoutCancel(ctx)
	client, err := resolveIGClient(ctx, r.igFactory, r.accounts, op.AccountID)
	if err != nil {
		if isReconcileRetryable(err, ctx) {
			return r.selfLoopReconcile(persistCtx, op, err.Error(), "", "")
		}
		return r.failReconcile(persistCtx, op, opErrorFromErr(err), "")
	}

	// Read comment state via GET /{comment_id}: 100/33 (not_found) proves deletion committed.
	// NEVER send a second DELETE (STORY-17-03).
	readCtx, cancel := withClockTimeout(ctx, r.clk, r.callTimeout)
	_, getErr := client.GetComment(readCtx, intent.CommentID)
	cancel()

	if getErr != nil {
		if e, ok := errs.As(getErr); ok && e.Code == errs.CodeNotFound {
			return r.publishReconcile(persistCtx, op, intent.CommentID, "", "", "", nil)
		}
		observeUpstreamError(persistCtx, r.guard, op.AccountID, domain.KindIGCommentDelete, getErr)
		if isReconcileRetryable(getErr, readCtx) {
			return r.selfLoopReconcile(persistCtx, op, getErr.Error(), "", "")
		}
		return r.failReconcile(persistCtx, op, opErrorFromErr(getErr), "")
	}

	if op.Attempts+1 >= r.maxAttempts {
		oe := OpError{
			Code:      string(errs.CodeUpstreamError),
			Kind:      string(errs.CodeUpstreamError),
			Message:   fmt.Sprintf("Instagram comment %s still present after %d reconcile attempts", intent.CommentID, r.maxAttempts),
			Hint:      "Check Instagram manually before retrying; no duplicate delete was sent.",
			Retryable: false,
		}
		return r.failReconcile(persistCtx, op, oe, "")
	}
	return r.selfLoopReconcile(persistCtx, op, "comment still present after ambiguous delete", "", "")
}
