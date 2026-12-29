package publish

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"unicode/utf8"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	untrustedPrefix             = "[untrusted] "
	maxUntrustedBodyRunes       = 300
	errCodeContainerTimeout     = "container_timeout"
	errCodeOutcomeUnknown       = "outcome_unknown"
	errCodeReconcileExhaust     = "reconcile_exhausted"
	scopeThreadsLocationTagging = "threads_location_tagging"
)

// isUnknownOutcome reports whether err represents an unclear write outcome
// (timeout, context cancel, EOF/connection reset, network error, or HTTP 5xx / unavailable)
// that must transition to OUTCOME_UNKNOWN rather than FAILED (FR-042 AC2).
func isUnknownOutcome(err error, ctx context.Context) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	if e, ok := errs.As(err); ok {
		if e.Code == errs.CodeUnavailable {
			return true
		}
	}
	if ctx != nil && ctx.Err() != nil {
		return true
	}
	return false
}

// isReconcileRetryable reports whether a reconcile read error should keep the op
// in OUTCOME_UNKNOWN with backoff instead of transitioning to FAILED.
func isReconcileRetryable(err error, ctx context.Context) bool {
	if isUnknownOutcome(err, ctx) {
		return true
	}
	if e, ok := errs.As(err); ok {
		return e.Code == errs.CodeUnavailable ||
			e.Code == errs.CodeRateLimited ||
			e.Code == errs.CodeReauthRequired ||
			e.Code == errs.CodeAccountIneligible
	}
	return false
}

// truncateUntrusted normalizes an upstream message to start with "[untrusted] "
// with at most 300 runes after the prefix (STORY-07-03 AC4).
func truncateUntrusted(msg string) string {
	src := strings.TrimPrefix(strings.TrimSpace(msg), untrustedPrefix)
	if utf8.RuneCountInString(src) > maxUntrustedBodyRunes {
		runes := []rune(src)
		src = string(runes[:maxUntrustedBodyRunes-1]) + "…"
	}
	return untrustedPrefix + src
}

func containerTimeoutOpError(containerID string) (OpError, *errs.Error) {
	details := map[string]any{"container_id": containerID}
	oe := OpError{
		Code:      errCodeContainerTimeout,
		Kind:      errCodeContainerTimeout,
		Message:   "container processing timed out",
		Hint:      "Meta did not finish processing the media container within 5 minutes; retry with a new operation.",
		Retryable: false,
		Details:   details,
	}
	domErr := errs.New(
		errs.CodeUpstreamError,
		"container processing timed out",
		errs.WithDetails{"error_code": errCodeContainerTimeout, "container_id": containerID},
		errs.WithHint(oe.Hint),
	)
	return oe, domErr
}

func containerFailedOpError(status, rawMsg string) (OpError, *errs.Error) {
	msg := strings.TrimSpace(rawMsg)
	if msg == "" {
		msg = "container " + strings.ToLower(status)
	}
	normMsg := truncateUntrusted(msg)
	domErr := errs.New(
		errs.CodeUpstreamError,
		fmt.Sprintf("container %s", strings.ToLower(status)),
		errs.WithUpstream(errs.UpstreamError{
			Message: normMsg,
		}),
	)
	var up *OpUpstreamError
	if domErr.Upstream != nil {
		up = &OpUpstreamError{
			ErrorCode: domErr.Upstream.Code,
			Subcode:   domErr.Upstream.Subcode,
			FBTraceID: domErr.Upstream.FBTraceID,
			Message:   domErr.Upstream.Message,
		}
	}
	oe := OpError{
		Code:      string(errs.CodeUpstreamError),
		Kind:      string(errs.CodeUpstreamError),
		Message:   domErr.Error(),
		Hint:      domErr.Hint,
		Retryable: false,
		Upstream:  up,
	}
	return oe, domErr
}

func opErrorFromErr(err error) OpError {
	if err == nil {
		return OpError{}
	}
	if e, ok := errs.As(err); ok {
		var up *OpUpstreamError
		if e.Upstream != nil {
			up = &OpUpstreamError{
				ErrorCode: e.Upstream.Code,
				Subcode:   e.Upstream.Subcode,
				FBTraceID: e.Upstream.FBTraceID,
				Message:   truncateUntrusted(e.Upstream.Message),
			}
		}
		return OpError{
			Code:      string(e.Code),
			Kind:      string(e.Code),
			Message:   e.Error(),
			Hint:      e.Hint,
			Retryable: e.Retryable,
			Details:   e.Details,
			Upstream:  up,
		}
	}
	return OpError{
		Code:      string(errs.CodeInternal),
		Kind:      string(errs.CodeInternal),
		Message:   err.Error(),
		Retryable: false,
	}
}

func outcomeUnknownOpError(cause string) OpError {
	return OpError{
		Code:      errCodeOutcomeUnknown,
		Kind:      errCodeOutcomeUnknown,
		Message:   cause,
		Hint:      OutcomeUnknownHint,
		Retryable: false,
	}
}

func reconcileExhaustedOpError(attempts int, cause string) OpError {
	return OpError{
		Code:      errCodeReconcileExhaust,
		Kind:      errCodeReconcileExhaust,
		Message:   cause,
		Hint:      OutcomeUnknownHint,
		Retryable: false,
		Details:   map[string]any{"attempts": attempts},
	}
}

func encodeOpError(oe OpError) string {
	b, err := json.Marshal(oe)
	if err != nil {
		return `{"code":"internal","message":"failed to encode error"}`
	}
	return string(obs.RedactJSON(b))
}

func encodeJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

func missingScopeError(scope string) *errs.Error {
	return errs.New(
		errs.CodeMissingScope,
		fmt.Sprintf("account is missing required scope %s", scope),
		errs.WithDetails{"scope": scope},
		errs.WithHint(fmt.Sprintf("Reconnect the account with accounts_connect and grant the %s permission.", scope)),
	)
}

func requiredScopeForPost(intent domain.PostIntent) string {
	if strings.TrimSpace(intent.LocationID) != "" {
		return scopeThreadsLocationTagging
	}
	return ""
}

func requiredScopeForKind(kind domain.Kind) string {
	switch kind {
	case domain.KindHideReply, domain.KindUnhideReply, domain.KindReviewReply:
		return accounts.ScopeThreadsManageReplies
	case domain.KindDeletePost:
		return accounts.ScopeThreadsDelete
	case domain.KindPost, domain.KindReply, domain.KindQuote, domain.KindChain, domain.KindRepost, domain.KindDisconnect,
		domain.KindIGPublish, domain.KindIGCommentReply, domain.KindIGCommentHide, domain.KindIGCommentDelete, domain.KindIGDMSend,
		domain.KindIGPrivateReply, domain.KindIGToggleComments, domain.KindIGDeleteMedia, domain.KindIGCollabRespond,
		domain.KindIGDMSetProfile, domain.KindIGBatchCommentActions, domain.KindThreadsBatchReplyActions:
		return ""
	default:
		return ""
	}
}

func transitionAndRecord(
	ctx context.Context,
	db *store.DB,
	clk clock.Clock,
	notifier domain.Notifier,
	auditHook ops.AuditHook,
	op domain.Operation,
	from, to domain.Phase,
	patch store.OpPatch,
	detail ops.EventDetail,
) error {
	if err := db.Operations().Transition(ctx, op.ID, from, to, patch); err != nil {
		return err
	}
	// Tag the transition event with actor="system" without mutating operations.approved_by.
	detailJSON := "{}"
	if b, err := json.Marshal(detail); err == nil {
		detailJSON = string(obs.RedactJSON(b))
	}
	_, _ = db.SQL().ExecContext(ctx, `
UPDATE operation_events
SET actor = ?, detail_json = CASE WHEN ? != '{}' THEN ? ELSE detail_json END
WHERE id = (
	SELECT id FROM operation_events
	WHERE op_id = ? AND from_phase = ? AND to_phase = ?
	ORDER BY id DESC LIMIT 1
)`, ops.ActorSystem, detailJSON, detailJSON, op.ID, string(from), string(to))

	if auditHook != nil {
		_ = auditHook.RecordOpEvent(ctx, ops.AuditEvent{
			At:          clk.Now().UTC(),
			PrincipalID: op.PrincipalID,
			Actor:       ops.ActorSystem,
			Action:      "operation." + strings.ToLower(string(to)),
			OpID:        op.ID,
			FromPhase:   from,
			ToPhase:     to,
			Detail:      detail,
		})
	}
	if notifier != nil {
		_ = notifier.Notify(ctx, domain.Notification{
			Kind:    NotificationKindResourceUpdated,
			OpID:    op.ID,
			Message: ops.OperationResourceURI(op.ID),
		})
	}
	return nil
}

func observeUpstreamError(ctx context.Context, guard UpstreamObserver, accountID string, kind domain.Kind, err error) {
	if guard == nil || err == nil {
		return
	}
	bucket, ok := BucketForKind(kind)
	if !ok {
		return
	}
	_ = guard.ObserveUpstream(ctx, accountID, bucket, err)
}

func applyQuotaPhase(ctx context.Context, q QuotaApplier, opID string, phase domain.Phase) {
	if q == nil || opID == "" {
		return
	}
	_ = q.ApplyPhase(ctx, opID, phase)
}

// commitChainLinkQuota commits one quota reservation for linkIndex of a chain op.
// It supports both per-link op_id keys (ChainLinkQuotaOpID) and multi-row op_id = opID reservations.
func commitChainLinkQuota(ctx context.Context, db *store.DB, q QuotaApplier, opID string, linkIndex int) {
	if db != nil && opID != "" {
		linkOpID := ChainLinkQuotaOpID(opID, linkIndex)
		res, err := db.SQL().ExecContext(ctx,
			`UPDATE quota_ledger SET state = 'committed' WHERE op_id = ? AND state = 'reserved'`,
			linkOpID,
		)
		if err == nil {
			if n, rErr := res.RowsAffected(); rErr == nil && n > 0 {
				return
			}
		}
		// Fallback: commit exactly one reserved row under the base opID if multiple rows share opID.
		res2, err := db.SQL().ExecContext(ctx, `
UPDATE quota_ledger
SET state = 'committed'
WHERE id = (
	SELECT id FROM quota_ledger
	WHERE op_id = ? AND state = 'reserved'
	ORDER BY id ASC
	LIMIT 1
)`, opID)
		if err == nil {
			if n, rErr := res2.RowsAffected(); rErr == nil && n > 0 {
				return
			}
		}
	}
	if q != nil {
		_ = q.ApplyPhase(ctx, ChainLinkQuotaOpID(opID, linkIndex), domain.PUBLISHED)
	}
}

// releaseChainUnpublishedQuota releases all reservations belonging to unpublished links of opID.
func releaseChainUnpublishedQuota(ctx context.Context, q QuotaApplier, opID string, links []ChainLinkState) {
	if q == nil || opID == "" {
		return
	}
	for _, link := range links {
		if link.Phase != domain.PUBLISHED {
			_ = q.ApplyPhase(ctx, ChainLinkQuotaOpID(opID, link.Index), domain.FAILED)
		}
	}
	// Also release any remaining reserved rows under the base opID (committed rows are untouched).
	_ = q.ApplyPhase(ctx, opID, domain.FAILED)
}

func updateContainerIDsInPlace(ctx context.Context, db *store.DB, clk clock.Clock, opID string, expectedPhase domain.Phase, containerIDsJSON string) error {
	nowStr := clk.Now().UTC().Format(sortableTimeLayout)
	_, err := db.SQL().ExecContext(ctx,
		`UPDATE operations SET container_ids_json = ?, updated_at = ? WHERE id = ? AND phase = ?`,
		containerIDsJSON, nowStr, opID, string(expectedPhase),
	)
	return err
}

func collectStagedIDs(mediaRefs []domain.MediaRef) []string {
	var ids []string
	for _, m := range mediaRefs {
		if strings.TrimSpace(m.StagedID) != "" {
			ids = append(ids, strings.TrimSpace(m.StagedID))
		}
	}
	return ids
}

func collectChainStagedIDs(links []domain.PostIntent) []string {
	var ids []string
	for _, l := range links {
		ids = append(ids, collectStagedIDs(l.Media)...)
	}
	return ids
}

func markStagedPublished(ctx context.Context, resolver MediaResolver, clk clock.Clock, stagedIDs []string) {
	if resolver == nil || len(stagedIDs) == 0 {
		return
	}
	now := clk.Now().UTC()
	for _, id := range stagedIDs {
		_ = resolver.MarkPublished(ctx, id, now)
	}
}
