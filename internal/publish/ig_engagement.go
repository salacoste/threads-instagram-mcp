package publish

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// PrivateReplyWindow is Meta's maximum age of a comment eligible for a private reply DM (STORY-23-01).
const PrivateReplyWindow = 7 * 24 * time.Hour

// IGDeleteMediaResult stores delete outcome metadata in operations.container_ids_json (STORY-23-02).
type IGDeleteMediaResult struct {
	Deleted       bool `json:"deleted"`
	AlreadyAbsent bool `json:"already_absent,omitempty"`
	U35Verified   bool `json:"u35_verified,omitempty"`
}

// ParseIGDeleteMediaResult decodes IGDeleteMediaResult from op.ContainerIDsJSON.
func ParseIGDeleteMediaResult(op domain.Operation) IGDeleteMediaResult {
	raw := strings.TrimSpace(op.ContainerIDsJSON)
	if raw == "" {
		return IGDeleteMediaResult{}
	}
	var res IGDeleteMediaResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return IGDeleteMediaResult{}
	}
	return res
}

// CheckPrivateReplyWindow enforces Meta's 7-day private reply window against commentTimestamp.
// If now - commentTimestamp > 7*24h, returns errs.CodePolicyViolation with reason "private_reply_window_closed".
func CheckPrivateReplyWindow(commentTimestamp, now time.Time) error {
	if commentTimestamp.IsZero() {
		return nil
	}
	if now.UTC().Sub(commentTimestamp.UTC()) > PrivateReplyWindow {
		return errs.New(
			errs.CodePolicyViolation,
			"comment is older than Meta's 7-day private reply window",
			errs.WithDetails{"reason": "private_reply_window_closed"},
			errs.WithHint("Comment is older than Meta's 7-day private reply window; use ig_reply_comment for a public reply."),
		)
	}
	return nil
}

func isMediaNotFoundErr(err error) bool {
	e, ok := errs.As(err)
	if !ok {
		return false
	}
	if e.Code == errs.CodeNotFound {
		return true
	}
	if e.Upstream != nil && e.Upstream.Code == 100 && e.Upstream.Subcode == 33 {
		return true
	}
	return false
}

func resolveIGEngagementClient(
	ctx context.Context,
	factory func(ctx context.Context, accountID string) (instagram.Client, error),
	accts *accounts.Registry,
	accountID string,
) (instagram.Client, instagram.EngagementClient, error) {
	client, err := resolveIGClient(ctx, factory, accts, accountID)
	if err != nil {
		return nil, nil, err
	}
	eng, ok := client.(instagram.EngagementClient)
	if !ok {
		return nil, nil, errs.New(errs.CodeInternal, "instagram client does not implement EngagementClient")
	}
	return client, eng, nil
}

func decodeIGEngagementIntent(kind domain.Kind, raw string) (domain.Intent, error) {
	switch kind {
	case domain.KindIGPrivateReply:
		var intent domain.IGPrivateReply
		if err := json.Unmarshal([]byte(raw), &intent); err != nil {
			return nil, fmt.Errorf("decode ig_private_reply intent: %w", err)
		}
		return intent, nil
	case domain.KindIGToggleComments:
		var intent domain.IGToggleComments
		if err := json.Unmarshal([]byte(raw), &intent); err != nil {
			return nil, fmt.Errorf("decode ig_toggle_comments intent: %w", err)
		}
		return intent, nil
	case domain.KindIGDeleteMedia:
		var intent domain.IGDeleteMedia
		if err := json.Unmarshal([]byte(raw), &intent); err != nil {
			return nil, fmt.Errorf("decode ig_delete_media intent: %w", err)
		}
		return intent, nil
	case domain.KindIGCollabRespond:
		var intent domain.IGCollabRespond
		if err := json.Unmarshal([]byte(raw), &intent); err != nil {
			return nil, fmt.Errorf("decode ig_collab_respond intent: %w", err)
		}
		return intent, nil
	case domain.KindPost, domain.KindReply, domain.KindQuote, domain.KindChain,
		domain.KindRepost, domain.KindHideReply, domain.KindUnhideReply,
		domain.KindDeletePost, domain.KindReviewReply, domain.KindDisconnect,
		domain.KindIGPublish, domain.KindIGCommentReply, domain.KindIGCommentHide,
		domain.KindIGCommentDelete, domain.KindIGDMSend, domain.KindIGDMSetProfile,
		domain.KindIGBatchCommentActions, domain.KindThreadsBatchReplyActions:
		return nil, fmt.Errorf("unsupported IG engagement operation kind %q", kind)
	default:
		return nil, fmt.Errorf("unsupported IG engagement operation kind %q", kind)
	}
}

// ExecuteIGEngagement validates approval (Invariant I2) and executes an approved EPIC-23
// Instagram engagement operation (ig_private_reply, ig_toggle_comments, ig_delete_media,
// ig_collab_respond) through the durable FSM and hash-chained audit log.
func (e *Executor) ExecuteIGEngagement(ctx context.Context, approval confirm.Approval) (domain.Operation, error) {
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

	kind := domain.Kind(op.Kind)
	intent, err := decodeIGEngagementIntent(kind, op.IntentJSON)
	if err != nil {
		return domain.Operation{}, errs.New(errs.CodeInternal, fmt.Sprintf("publish: %v", err))
	}

	computedDigest, err := domain.PayloadDigest(intent)
	if err != nil || computedDigest != op.PayloadDigest {
		return domain.Operation{}, errs.New(errs.CodeConfirmationMismatch, "operation intent digest mismatch")
	}

	switch in := intent.(type) {
	case domain.IGPrivateReply:
		return e.executeIGPrivateReply(ctx, op, in)
	case domain.IGToggleComments:
		return e.executeIGToggleComments(ctx, op, in)
	case domain.IGDeleteMedia:
		return e.executeIGDeleteMedia(ctx, op, in)
	case domain.IGCollabRespond:
		return e.executeIGCollabRespond(ctx, op, in)
	default:
		return domain.Operation{}, errs.InvalidArgument("kind", fmt.Sprintf("unsupported operation kind %q", op.Kind))
	}
}

func (e *Executor) executeIGPrivateReply(ctx context.Context, op domain.Operation, intent domain.IGPrivateReply) (domain.Operation, error) {
	client, eng, err := resolveIGEngagementClient(ctx, e.igFactory, e.accounts, op.AccountID)
	if err != nil {
		return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(err), err, "")
	}

	dmBase, err := resolveIGMetaUserID(ctx, e.accounts, op, client)
	if err != nil {
		return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(err), err, "")
	}

	// Re-fetch comment and re-verify 7-day window at Execute time (window may have closed while waiting for confirmation).
	cm, getErr := client.GetComment(ctx, intent.CommentID)
	if getErr != nil {
		return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(getErr), getErr, "")
	}
	if winErr := CheckPrivateReplyWindow(cm.Timestamp, e.clk.Now()); winErr != nil {
		return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(winErr), winErr, "")
	}

	// Invariant I3: persist PUBLISHING via CAS BEFORE calling SendPrivateReply.
	if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
		domain.APPROVED, domain.PUBLISHING,
		store.OpPatch{},
		ops.EventDetail{},
	); err != nil {
		return domain.Operation{}, err
	}

	callCtx, cancel := withClockTimeout(ctx, e.clk, e.publishTimeout)
	msgID, callErr := eng.SendPrivateReply(callCtx, dmBase, intent.CommentID, intent.Text)
	cancel()

	if callErr != nil {
		persistCtx := context.WithoutCancel(ctx)
		observeUpstreamError(persistCtx, e.guard, op.AccountID, domain.KindIGPrivateReply, callErr)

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

func (e *Executor) executeIGToggleComments(ctx context.Context, op domain.Operation, intent domain.IGToggleComments) (domain.Operation, error) {
	_, eng, err := resolveIGEngagementClient(ctx, e.igFactory, e.accounts, op.AccountID)
	if err != nil {
		return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(err), err, "")
	}

	// Invariant I3: persist PUBLISHING via CAS BEFORE calling SetCommentsEnabled.
	if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
		domain.APPROVED, domain.PUBLISHING,
		store.OpPatch{},
		ops.EventDetail{},
	); err != nil {
		return domain.Operation{}, err
	}

	callCtx, cancel := withClockTimeout(ctx, e.clk, e.publishTimeout)
	callErr := eng.SetCommentsEnabled(callCtx, intent.MediaID, intent.CommentEnabled)
	cancel()

	if callErr != nil {
		persistCtx := context.WithoutCancel(ctx)
		observeUpstreamError(persistCtx, e.guard, op.AccountID, domain.KindIGToggleComments, callErr)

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
		store.OpPatch{MediaID: intent.MediaID},
		ops.EventDetail{MediaID: intent.MediaID},
	); err != nil {
		return domain.Operation{}, err
	}
	return e.db.Operations().Get(ctx, op.ID)
}

func (e *Executor) executeIGDeleteMedia(ctx context.Context, op domain.Operation, intent domain.IGDeleteMedia) (domain.Operation, error) {
	_, eng, err := resolveIGEngagementClient(ctx, e.igFactory, e.accounts, op.AccountID)
	if err != nil {
		return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(err), err, "")
	}

	// Invariant I3: persist PUBLISHING via CAS BEFORE calling DeleteMedia.
	if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
		domain.APPROVED, domain.PUBLISHING,
		store.OpPatch{},
		ops.EventDetail{},
	); err != nil {
		return domain.Operation{}, err
	}

	callCtx, cancel := withClockTimeout(ctx, e.clk, e.publishTimeout)
	callErr := eng.DeleteMedia(callCtx, intent.MediaID)
	cancel()

	if callErr != nil {
		persistCtx := context.WithoutCancel(ctx)
		if isMediaNotFoundErr(callErr) {
			resJSON := encodeJSON(IGDeleteMediaResult{Deleted: true, AlreadyAbsent: true})
			if err := transitionAndRecord(persistCtx, e.db, e.clk, e.notifier, e.auditHook, op,
				domain.PUBLISHING, domain.PUBLISHED,
				store.OpPatch{MediaID: intent.MediaID, ContainerIDsJSON: resJSON},
				ops.EventDetail{MediaID: intent.MediaID, Reason: "already_absent"},
			); err != nil {
				return domain.Operation{}, err
			}
			return e.db.Operations().Get(persistCtx, op.ID)
		}

		// U35 workaround (STORY-23-02): Meta sometimes returns HTTP 500 or an ambiguous error
		// after actually deleting the media. Probe GET /{media_id}; if Meta returns 404 or
		// code 100 subcode 33, resolve cleanly as PUBLISHED (deleted: true, already_absent: true).
		probeCtx, probeCancel := withClockTimeout(persistCtx, e.clk, e.publishTimeout)
		_, probeErr := eng.GetMediaSummary(probeCtx, intent.MediaID)
		probeCancel()

		if probeErr != nil && isMediaNotFoundErr(probeErr) {
			resJSON := encodeJSON(IGDeleteMediaResult{Deleted: true, AlreadyAbsent: true, U35Verified: true})
			if err := transitionAndRecord(persistCtx, e.db, e.clk, e.notifier, e.auditHook, op,
				domain.PUBLISHING, domain.PUBLISHED,
				store.OpPatch{MediaID: intent.MediaID, ContainerIDsJSON: resJSON},
				ops.EventDetail{MediaID: intent.MediaID, Reason: "u35_verified_absent"},
			); err != nil {
				return domain.Operation{}, err
			}
			return e.db.Operations().Get(persistCtx, op.ID)
		}

		observeUpstreamError(persistCtx, e.guard, op.AccountID, domain.KindIGDeleteMedia, callErr)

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

	resJSON := encodeJSON(IGDeleteMediaResult{Deleted: true})
	if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
		domain.PUBLISHING, domain.PUBLISHED,
		store.OpPatch{MediaID: intent.MediaID, ContainerIDsJSON: resJSON},
		ops.EventDetail{MediaID: intent.MediaID},
	); err != nil {
		return domain.Operation{}, err
	}
	return e.db.Operations().Get(ctx, op.ID)
}

func (e *Executor) executeIGCollabRespond(ctx context.Context, op domain.Operation, intent domain.IGCollabRespond) (domain.Operation, error) {
	client, eng, err := resolveIGEngagementClient(ctx, e.igFactory, e.accounts, op.AccountID)
	if err != nil {
		return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(err), err, "")
	}

	igUserID, err := resolveIGMetaUserID(ctx, e.accounts, op, client)
	if err != nil {
		return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(err), err, "")
	}

	// Invariant I3: persist PUBLISHING via CAS BEFORE calling RespondCollabInvite.
	if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
		domain.APPROVED, domain.PUBLISHING,
		store.OpPatch{},
		ops.EventDetail{},
	); err != nil {
		return domain.Operation{}, err
	}

	callCtx, cancel := withClockTimeout(ctx, e.clk, e.publishTimeout)
	callErr := eng.RespondCollabInvite(callCtx, igUserID, intent.MediaID, intent.Accept)
	cancel()

	if callErr != nil {
		persistCtx := context.WithoutCancel(ctx)
		observeUpstreamError(persistCtx, e.guard, op.AccountID, domain.KindIGCollabRespond, callErr)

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
		store.OpPatch{MediaID: intent.MediaID},
		ops.EventDetail{MediaID: intent.MediaID},
	); err != nil {
		return domain.Operation{}, err
	}
	return e.db.Operations().Get(ctx, op.ID)
}

// ReconcileIGDeleteMedia resolves an OUTCOME_UNKNOWN ig_delete_media operation via U35
// GET /{media_id} probing without ever sending a duplicate DELETE (STORY-23-02).
func (r *Reconciler) ReconcileIGDeleteMedia(ctx context.Context, op domain.Operation, intent domain.IGDeleteMedia) (domain.Operation, error) {
	persistCtx := context.WithoutCancel(ctx)
	_, eng, err := resolveIGEngagementClient(ctx, r.igFactory, r.accounts, op.AccountID)
	if err != nil {
		if isReconcileRetryable(err, ctx) {
			return r.selfLoopReconcile(persistCtx, op, err.Error(), "", "")
		}
		return r.failReconcile(persistCtx, op, opErrorFromErr(err), "")
	}

	readCtx, cancel := withClockTimeout(ctx, r.clk, r.callTimeout)
	_, getErr := eng.GetMediaSummary(readCtx, intent.MediaID)
	cancel()

	if getErr != nil {
		if isMediaNotFoundErr(getErr) {
			resJSON := encodeJSON(IGDeleteMediaResult{Deleted: true, AlreadyAbsent: true, U35Verified: true})
			return r.publishReconcile(persistCtx, op, intent.MediaID, "", "", resJSON, nil)
		}
		observeUpstreamError(persistCtx, r.guard, op.AccountID, domain.KindIGDeleteMedia, getErr)
		if isReconcileRetryable(getErr, readCtx) {
			return r.selfLoopReconcile(persistCtx, op, getErr.Error(), "", "")
		}
		return r.failReconcile(persistCtx, op, opErrorFromErr(getErr), "")
	}

	if op.Attempts+1 >= r.maxAttempts {
		oe := OpError{
			Code:      string(errs.CodeUpstreamError),
			Kind:      string(errs.CodeUpstreamError),
			Message:   fmt.Sprintf("Instagram media %s still present after %d reconcile attempts", intent.MediaID, r.maxAttempts),
			Hint:      "Check Instagram manually before retrying; no duplicate delete was sent.",
			Retryable: false,
		}
		return r.failReconcile(persistCtx, op, oe, "")
	}
	return r.selfLoopReconcile(persistCtx, op, "media still present after ambiguous delete", "", "")
}
