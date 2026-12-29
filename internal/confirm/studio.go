package confirm

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	// ChannelWebStudio identifies a human confirmation performed through the embedded Web Studio.
	ChannelWebStudio Channel = "web_studio"

	studioDecisionApprove    = "approve"
	studioDecisionReject     = "reject"
	studioDecisionSchedule   = "schedule"
	studioDecisionReschedule = "reschedule"

	studioMaxThreadsHorizon = 60 * 24 * time.Hour
	studioMaxIGHorizon      = 90 * 24 * time.Hour
)

// StudioDecision captures a human browser decision submitted from Web Studio.
// SessionID MUST identify an authenticated human browser session (never an AI Bearer token).
type StudioDecision struct {
	OpID           string
	PrincipalID    string
	SessionID      string
	ExpectedDigest string
	Decision       string // "approve" | "reject" | "schedule" | "reschedule"
	ScheduleAt     time.Time
	ReauthConfirm  string // Required for ClassDestructive: "DELETE " + ShortOpID(OpID)
}

// StudioDecider executes human browser decisions from Web Studio strictly inside package confirm,
// minting confirm.Approval privately so Approval never crosses package boundaries (rule R5).
type StudioDecider struct {
	DB           *store.DB
	Ops          PageOps
	Jobs         jobs.Enqueuer
	Audit        *audit.Log
	Clock        clock.Clock
	GrantCodec   *StateCodec
	GrantCodecFn func(ctx context.Context) (*StateCodec, error)
}

// ShortOpID returns the canonical short display prefix of opID (up to 8 characters).
func ShortOpID(opID string) string {
	id := strings.TrimSpace(opID)
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// DestructiveConfirmPhrase returns the exact re-confirmation phrase required for
// approving a ClassDestructive operation in Web Studio ("DELETE " + ShortOpID(opID)).
func DestructiveConfirmPhrase(opID string) string {
	return "DELETE " + ShortOpID(opID)
}

// ClassifyOperation classifies an operation's safety class for confirmation enforcement,
// including dynamic destructive escalation on ig_batch_comment_actions containing "delete".
func ClassifyOperation(op domain.Operation) Class {
	switch domain.Kind(op.Kind) {
	case domain.KindDeletePost,
		domain.KindDisconnect,
		domain.KindIGCommentDelete,
		domain.KindIGDeleteMedia:
		return ClassDestructive
	case domain.KindIGBatchCommentActions:
		if strings.TrimSpace(op.IntentJSON) != "" {
			var intent domain.IGBatchCommentActionsIntent
			if err := json.Unmarshal([]byte(op.IntentJSON), &intent); err == nil && intent.HasDestructive() {
				return ClassDestructive
			}
		}
		return ClassWrite
	case domain.KindPost,
		domain.KindReply,
		domain.KindQuote,
		domain.KindChain,
		domain.KindRepost,
		domain.KindHideReply,
		domain.KindUnhideReply,
		domain.KindReviewReply,
		domain.KindIGPublish,
		domain.KindIGCommentReply,
		domain.KindIGCommentHide,
		domain.KindIGDMSend,
		domain.KindIGPrivateReply,
		domain.KindIGToggleComments,
		domain.KindIGCollabRespond,
		domain.KindIGDMSetProfile,
		domain.KindThreadsBatchReplyActions:
		return ClassWrite
	default:
		return ClassWrite
	}
}

// Decide validates req against op state, digest binding, human session presence, and
// destructive confirmation rules, then executes approve/reject/schedule/reschedule
// by minting confirm.Approval privately inside package confirm.
func (d *StudioDecider) Decide(ctx context.Context, req StudioDecision) (domain.Operation, jobs.JobID, error) {
	if d == nil || d.DB == nil || d.Ops == nil {
		return domain.Operation{}, "", errs.New(errs.CodeInternal, "studio decider is not initialized")
	}

	opID := strings.TrimSpace(req.OpID)
	if opID == "" {
		return domain.Operation{}, "", errs.InvalidArgument("op_id", "op_id is required")
	}
	principalID := strings.TrimSpace(req.PrincipalID)
	if principalID == "" {
		return domain.Operation{}, "", errs.New(
			errs.CodeConfirmationDenied,
			"authenticated principal is required",
			errs.WithDetails{"reason": "principal_required"},
		)
	}
	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID == "" {
		return domain.Operation{}, "", errs.New(
			errs.CodeConfirmationDenied,
			"human browser session is required for Web Studio approval decisions",
			errs.WithDetails{"reason": "human_session_required"},
		)
	}

	decision := strings.ToLower(strings.TrimSpace(req.Decision))
	switch decision {
	case studioDecisionApprove, studioDecisionReject, studioDecisionSchedule, studioDecisionReschedule:
	default:
		return domain.Operation{}, "", errs.InvalidArgument(
			"decision",
			fmt.Sprintf("unsupported decision %q; allowed: approve, reject, schedule, reschedule", req.Decision),
		)
	}

	op, err := d.DB.Operations().Get(ctx, opID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return domain.Operation{}, "", errs.New(errs.CodeNotFound, fmt.Sprintf("operation %q not found", opID))
		}
		return domain.Operation{}, "", fmt.Errorf("confirm: load operation %s: %w", opID, err)
	}

	if op.PrincipalID != principalID {
		d.recordAudit(ctx, principalID, op.ID, "studio.approval_denied", map[string]any{
			"reason":             "foreign_principal",
			"owner_principal_id": op.PrincipalID,
			"channel":            string(ChannelWebStudio),
		})
		return domain.Operation{}, "", errs.New(errs.CodeNotFound, fmt.Sprintf("operation %q not found", opID))
	}

	expectedDigest := strings.TrimSpace(req.ExpectedDigest)
	if expectedDigest == "" || subtle.ConstantTimeCompare([]byte(expectedDigest), []byte(op.PayloadDigest)) != 1 {
		return domain.Operation{}, "", errs.New(
			errs.CodeConflict,
			"operation payload digest does not match expected_digest; reload preview before deciding",
			errs.WithDetails{"reason": "digest_mismatch"},
		)
	}

	class := ClassifyOperation(op)
	if class == ClassDestructive {
		if decision == studioDecisionSchedule || decision == studioDecisionReschedule {
			return domain.Operation{}, "", errs.New(
				errs.CodeConfirmationDenied,
				"destructive operations cannot be scheduled",
				errs.WithDetails{"reason": "destructive_schedule_forbidden"},
			)
		}
		if decision == studioDecisionApprove {
			wantPhrase := DestructiveConfirmPhrase(op.ID)
			gotPhrase := strings.TrimSpace(req.ReauthConfirm)
			if subtle.ConstantTimeCompare([]byte(gotPhrase), []byte(wantPhrase)) != 1 {
				return domain.Operation{}, "", errs.New(
					errs.CodeConfirmationDenied,
					fmt.Sprintf("destructive operation requires exact confirmation phrase %q", wantPhrase),
					errs.WithDetails{"reason": "reauth_confirm_mismatch"},
				)
			}
		}
	}

	now := d.now()

	switch decision {
	case studioDecisionReject:
		return d.decideReject(ctx, op, principalID, sessionID, now)
	case studioDecisionSchedule:
		return d.decideSchedule(ctx, op, principalID, sessionID, req.ScheduleAt, now)
	case studioDecisionReschedule:
		return d.decideReschedule(ctx, op, principalID, sessionID, req.ScheduleAt, now)
	case studioDecisionApprove:
		return d.decideApprove(ctx, op, principalID, sessionID, class, now)
	default:
		return domain.Operation{}, "", errs.InvalidArgument("decision", "unsupported decision")
	}
}

func (d *StudioDecider) checkPreparedAndUnexpired(op domain.Operation, now time.Time) error {
	if op.Phase == domain.EXPIRED {
		return errs.New(
			errs.CodeApprovalExpired,
			fmt.Sprintf("operation %s has expired", op.ID),
			errs.WithDetails{"phase": string(op.Phase)},
		)
	}
	if op.Phase != domain.PREPARED {
		return errs.New(
			errs.CodeConflict,
			fmt.Sprintf("operation %s is in phase %s and cannot be decided", op.ID, op.Phase),
			errs.WithDetails{"phase": string(op.Phase)},
		)
	}
	if !op.ExpiresAt.IsZero() && !now.Before(op.ExpiresAt.UTC()) {
		return errs.New(
			errs.CodeApprovalExpired,
			fmt.Sprintf("operation %s has expired", op.ID),
			errs.WithDetails{"phase": string(domain.EXPIRED)},
		)
	}
	return nil
}

func (d *StudioDecider) decideReject(
	ctx context.Context,
	op domain.Operation,
	principalID, sessionID string,
	now time.Time,
) (domain.Operation, jobs.JobID, error) {
	if err := d.checkPreparedAndUnexpired(op, now); err != nil {
		return domain.Operation{}, "", err
	}
	rejected, err := d.Ops.Reject(ctx, op.ID, principalID)
	if err != nil {
		return domain.Operation{}, "", err
	}
	d.recordAudit(ctx, principalID, op.ID, "studio.decision", map[string]any{
		"decision":        studioDecisionReject,
		"channel":         string(ChannelWebStudio),
		"session_id_hash": HashToken(sessionID),
		"phase":           string(rejected.Phase),
	})
	return rejected, "", nil
}

func (d *StudioDecider) decideApprove(
	ctx context.Context,
	op domain.Operation,
	principalID, sessionID string,
	class Class,
	now time.Time,
) (domain.Operation, jobs.JobID, error) {
	if err := d.checkPreparedAndUnexpired(op, now); err != nil {
		return domain.Operation{}, "", err
	}

	approval := newApproval(op.ID, op.PayloadDigest, op.PrincipalID, string(ChannelWebStudio), now)
	approvedOp, err := d.Ops.Approve(ctx, approval)
	if err != nil {
		return domain.Operation{}, "", err
	}

	if d.Jobs == nil {
		d.recordAudit(ctx, principalID, op.ID, "studio.decision", map[string]any{
			"decision":        studioDecisionApprove,
			"channel":         string(ChannelWebStudio),
			"session_id_hash": HashToken(sessionID),
			"phase":           string(approvedOp.Phase),
		})
		return approvedOp, "", nil
	}

	codec, err := d.resolveGrantCodec(ctx)
	if err != nil {
		return domain.Operation{}, "", err
	}

	if class != ClassDestructive && !approvedOp.ScheduledAt.IsZero() && approvedOp.ScheduledAt.UTC().After(now) {
		scheduledOp, jobID, err := d.Ops.Schedule(ctx, approval, approvedOp.ScheduledAt.UTC(), codec, d.Jobs)
		if err != nil {
			return domain.Operation{}, "", err
		}
		d.recordAudit(ctx, principalID, op.ID, "studio.decision", map[string]any{
			"decision":        studioDecisionApprove,
			"channel":         string(ChannelWebStudio),
			"session_id_hash": HashToken(sessionID),
			"phase":           string(scheduledOp.Phase),
			"job_id":          string(jobID),
		})
		return scheduledOp, jobID, nil
	}

	grant, err := SealApproved(codec, approval, approvedOp)
	if err != nil {
		return domain.Operation{}, "", err
	}
	payloadBytes, err := json.Marshal(approvedJobPayload{
		OpID:  approvedOp.ID,
		Grant: grant,
	})
	if err != nil {
		return domain.Operation{}, "", fmt.Errorf("confirm: marshal execute_approved payload: %w", err)
	}
	jobID, err := d.Jobs.Enqueue(ctx, jobs.Job{
		Kind:        jobs.KindExecuteApproved,
		PayloadJSON: payloadBytes,
		DedupeKey:   ApprovedJobDedupeKey(approvedOp.ID),
	}, now)
	if err != nil {
		return domain.Operation{}, "", fmt.Errorf("confirm: enqueue execute_approved for %s: %w", approvedOp.ID, err)
	}

	d.recordAudit(ctx, principalID, op.ID, "studio.decision", map[string]any{
		"decision":        studioDecisionApprove,
		"channel":         string(ChannelWebStudio),
		"session_id_hash": HashToken(sessionID),
		"phase":           string(approvedOp.Phase),
		"job_id":          string(jobID),
	})
	return approvedOp, jobID, nil
}

func (d *StudioDecider) decideSchedule(
	ctx context.Context,
	op domain.Operation,
	principalID, sessionID string,
	scheduleAt time.Time,
	now time.Time,
) (domain.Operation, jobs.JobID, error) {
	if err := d.checkPreparedAndUnexpired(op, now); err != nil {
		return domain.Operation{}, "", err
	}
	if err := validateStudioScheduleHorizon(domain.Kind(op.Kind), now, scheduleAt); err != nil {
		return domain.Operation{}, "", err
	}
	if d.Jobs == nil {
		return domain.Operation{}, "", errs.New(errs.CodeInternal, "job scheduler is not configured")
	}
	codec, err := d.resolveGrantCodec(ctx)
	if err != nil {
		return domain.Operation{}, "", err
	}

	approval := newApproval(op.ID, op.PayloadDigest, op.PrincipalID, string(ChannelWebStudio), now)
	scheduledOp, jobID, err := d.Ops.Schedule(ctx, approval, scheduleAt.UTC(), codec, d.Jobs)
	if err != nil {
		return domain.Operation{}, "", err
	}

	d.recordAudit(ctx, principalID, op.ID, "studio.decision", map[string]any{
		"decision":        studioDecisionSchedule,
		"channel":         string(ChannelWebStudio),
		"session_id_hash": HashToken(sessionID),
		"phase":           string(scheduledOp.Phase),
		"schedule_at":     scheduleAt.UTC().Format(time.RFC3339),
		"job_id":          string(jobID),
	})
	return scheduledOp, jobID, nil
}

func (d *StudioDecider) decideReschedule(
	ctx context.Context,
	op domain.Operation,
	principalID, sessionID string,
	scheduleAt time.Time,
	now time.Time,
) (domain.Operation, jobs.JobID, error) {
	if op.Phase != domain.SCHEDULED {
		return domain.Operation{}, "", errs.New(
			errs.CodeConflict,
			fmt.Sprintf("operation %s is in phase %s and cannot be rescheduled", op.ID, op.Phase),
			errs.WithDetails{"phase": string(op.Phase)},
		)
	}
	if err := validateStudioScheduleHorizon(domain.Kind(op.Kind), now, scheduleAt); err != nil {
		return domain.Operation{}, "", err
	}
	if d.Jobs == nil {
		return domain.Operation{}, "", errs.New(errs.CodeInternal, "job scheduler is not configured")
	}
	codec, err := d.resolveGrantCodec(ctx)
	if err != nil {
		return domain.Operation{}, "", err
	}

	// Atomically cancel any pending publish_scheduled job(s) for op.ID, clear their dedupe_key
	// so the fresh job can claim the canonical dedupe_key, and transition SCHEDULED -> APPROVED.
	dedupeKey := "publish_scheduled:" + op.ID
	tx, err := d.DB.SQL().BeginTx(ctx, nil)
	if err != nil {
		return domain.Operation{}, "", fmt.Errorf("confirm: begin reschedule tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	_, err = tx.ExecContext(ctx, `
		UPDATE jobs
		SET state = ?, dedupe_key = ''
		WHERE kind = ? AND state = ? AND (dedupe_key = ? OR payload_json LIKE ?)
	`, string(jobs.StateCancelled), string(jobs.KindPublishScheduled), string(jobs.StatePending), dedupeKey, "%"+op.ID+"%")
	if err != nil {
		return domain.Operation{}, "", fmt.Errorf("confirm: cancel old scheduled job for %s: %w", op.ID, err)
	}

	// Also clear dedupe_key on any previously cancelled rows with this dedupeKey so Enqueue creates a new job.
	_, err = tx.ExecContext(ctx, `
		UPDATE jobs
		SET dedupe_key = ''
		WHERE kind = ? AND state = ? AND dedupe_key = ?
	`, string(jobs.KindPublishScheduled), string(jobs.StateCancelled), dedupeKey)
	if err != nil {
		return domain.Operation{}, "", fmt.Errorf("confirm: clear cancelled dedupe_key for %s: %w", op.ID, err)
	}

	if err := tx.Commit(); err != nil {
		return domain.Operation{}, "", fmt.Errorf("confirm: commit reschedule cancel tx: %w", err)
	}
	committed = true

	if err := d.DB.Operations().Transition(ctx, op.ID, domain.SCHEDULED, domain.APPROVED, store.OpPatch{
		ApprovedBy: principalID,
	}); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return domain.Operation{}, "", errs.New(
				errs.CodeConflict,
				fmt.Sprintf("operation %s changed phase concurrently", op.ID),
			)
		}
		return domain.Operation{}, "", fmt.Errorf("confirm: transition scheduled->approved for %s: %w", op.ID, err)
	}

	approval := newApproval(op.ID, op.PayloadDigest, op.PrincipalID, string(ChannelWebStudio), now)
	scheduledOp, jobID, err := d.Ops.Schedule(ctx, approval, scheduleAt.UTC(), codec, d.Jobs)
	if err != nil {
		return domain.Operation{}, "", err
	}

	d.recordAudit(ctx, principalID, op.ID, "studio.reschedule", map[string]any{
		"decision":        studioDecisionReschedule,
		"channel":         string(ChannelWebStudio),
		"session_id_hash": HashToken(sessionID),
		"phase":           string(scheduledOp.Phase),
		"schedule_at":     scheduleAt.UTC().Format(time.RFC3339),
		"job_id":          string(jobID),
	})
	return scheduledOp, jobID, nil
}

func validateStudioScheduleHorizon(kind domain.Kind, now, runAt time.Time) error {
	if runAt.IsZero() {
		return errs.New(
			errs.CodeInvalidArgument,
			"schedule_at is required",
			errs.WithDetails{"field": "schedule_at", "reason": "format"},
		)
	}
	nowUTC := now.UTC()
	runUTC := runAt.UTC()
	if !runUTC.After(nowUTC) {
		return errs.New(
			errs.CodeInvalidArgument,
			"schedule_at must be in the future",
			errs.WithDetails{"field": "schedule_at", "reason": "in_past"},
		)
	}
	horizon := studioMaxThreadsHorizon
	label := "60-day"
	if kind == domain.KindIGPublish {
		horizon = studioMaxIGHorizon
		label = "90-day"
	}
	maxAt := nowUTC.Add(horizon)
	if runUTC.After(maxAt) {
		return errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("schedule_at exceeds %s scheduling horizon", label),
			errs.WithDetails{
				"field":  "schedule_at",
				"reason": "beyond_horizon",
				"max":    maxAt.Format(time.RFC3339),
			},
		)
	}
	return nil
}

func (d *StudioDecider) now() time.Time {
	if d != nil && d.Clock != nil {
		return d.Clock.Now().UTC()
	}
	return clock.Real{}.Now().UTC()
}

func (d *StudioDecider) resolveGrantCodec(ctx context.Context) (*StateCodec, error) {
	if d.GrantCodecFn != nil {
		codec, err := d.GrantCodecFn(ctx)
		if err != nil {
			return nil, err
		}
		if codec == nil || len(codec.key) == 0 {
			return nil, errs.New(errs.CodeInternal, "confirm: empty grant codec")
		}
		return codec, nil
	}
	if d.GrantCodec != nil && len(d.GrantCodec.key) > 0 {
		return d.GrantCodec, nil
	}
	return nil, errs.New(errs.CodeInternal, "confirm: grant codec is not configured")
}

func (d *StudioDecider) recordAudit(ctx context.Context, principalID, opID, action string, detail map[string]any) {
	if d.Audit == nil {
		return
	}
	_, _ = d.Audit.Append(ctx, audit.Entry{
		At:          d.now(),
		PrincipalID: principalID,
		Actor:       "human:" + principalID,
		Action:      action,
		Target:      opID,
		OpID:        opID,
		Detail:      detail,
	})
}
