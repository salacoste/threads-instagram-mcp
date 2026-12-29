package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// MaxScheduleHorizon is the maximum future scheduling horizon (60 days per index-b A8, FR-093 AC2).
const MaxScheduleHorizon = 60 * 24 * time.Hour

// maxIGScheduleHorizon is the maximum future scheduling horizon for Instagram posts (90 days, FR-203).
const maxIGScheduleHorizon = 90 * 24 * time.Hour

func validateScheduleAtHorizon(now, runAt time.Time, horizon time.Duration, label string) error {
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

// ScheduledJobPayload is the JSON payload persisted in a KindPublishScheduled job.
type ScheduledJobPayload struct {
	OpID  string                 `json:"op_id"`
	Grant confirm.ScheduledGrant `json:"grant"`
}

// ScheduledJobDedupeKey returns the idempotent job deduplication key for opID.
func ScheduledJobDedupeKey(opID string) string {
	return "publish_scheduled:" + opID
}

// ValidateScheduleAt verifies that runAt is strictly after now and at most now + MaxScheduleHorizon.
func ValidateScheduleAt(now, runAt time.Time) error {
	return validateScheduleAtHorizon(now, runAt, MaxScheduleHorizon, "60-day")
}

// Schedule validates runAt against the horizon (60 days for Threads, 90 days for IG), ensures
// approval matches op (I2), transitions PREPARED -> APPROVED -> SCHEDULED (or APPROVED -> SCHEDULED)
// setting scheduled_at, seals a ScheduledGrant, enqueues a KindPublishScheduled job, and releases
// any prepare-time quota reservation so the scheduled job re-reserves at execution time (STORY-14-02).
func (s *Service) Schedule(
	ctx context.Context,
	approval confirm.Approval,
	runAt time.Time,
	codec *confirm.StateCodec,
	enq jobs.Enqueuer,
) (domain.Operation, jobs.JobID, error) {
	if s == nil || s.db == nil || s.clk == nil {
		return domain.Operation{}, "", errs.New(errs.CodeInternal, "ops service is not initialized")
	}
	if codec == nil {
		return domain.Operation{}, "", errs.New(errs.CodeInternal, "confirmation state codec is required")
	}
	if enq == nil {
		return domain.Operation{}, "", errs.New(errs.CodeInternal, "job enqueuer is required")
	}

	now := s.clk.Now().UTC()
	if !approval.Valid() || approval.OpID() == "" || approval.Digest() == "" {
		return domain.Operation{}, "", errs.New(errs.CodeConfirmationMismatch, "approval is invalid or empty")
	}

	op, err := s.db.Operations().Get(ctx, approval.OpID())
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return domain.Operation{}, "", errs.New(errs.CodeConfirmationMismatch, "operation not found for approval")
		}
		return domain.Operation{}, "", fmt.Errorf("ops: load operation %s: %w", approval.OpID(), err)
	}

	if domain.Kind(op.Kind) == domain.KindIGPublish {
		if err := validateScheduleAtHorizon(now, runAt, maxIGScheduleHorizon, "90-day"); err != nil {
			return domain.Operation{}, "", err
		}
	} else {
		if err := ValidateScheduleAt(now, runAt); err != nil {
			return domain.Operation{}, "", err
		}
	}

	// Invariant I2: verify payload digest and principal binding before any mutation.
	if op.PayloadDigest != approval.Digest() || op.PrincipalID != approval.Principal() {
		return domain.Operation{}, "", errs.New(errs.CodeConfirmationMismatch, "approval does not match operation digest or principal")
	}

	switch op.Phase {
	case domain.PREPARED:
		approved, appErr := s.Approve(ctx, approval)
		if appErr != nil {
			return domain.Operation{}, "", appErr
		}
		op = approved
	case domain.APPROVED:
		// Already approved; proceed directly to SCHEDULED.
	case domain.SCHEDULED,
		domain.CONTAINER_CREATED,
		domain.CONTAINER_READY,
		domain.PUBLISHING,
		domain.PUBLISHED,
		domain.FAILED,
		domain.CANCELLED,
		domain.EXPIRED,
		domain.MISSED,
		domain.OUTCOME_UNKNOWN:
		return domain.Operation{}, "", errs.New(
			errs.CodeConflict,
			fmt.Sprintf("operation %s is in phase %s and cannot be scheduled", op.ID, op.Phase),
			errs.WithDetails{"phase": string(op.Phase)},
		)
	default:
		return domain.Operation{}, "", errs.New(
			errs.CodeConflict,
			fmt.Sprintf("operation %s is in phase %s and cannot be scheduled", op.ID, op.Phase),
			errs.WithDetails{"phase": string(op.Phase)},
		)
	}

	runUTC := runAt.UTC()
	opForSeal := op
	opForSeal.ScheduledAt = runUTC
	grant, err := confirm.SealScheduled(codec, approval, opForSeal)
	if err != nil {
		return domain.Operation{}, "", err
	}

	payloadBytes, err := json.Marshal(ScheduledJobPayload{
		OpID:  op.ID,
		Grant: grant,
	})
	if err != nil {
		return domain.Operation{}, "", fmt.Errorf("ops: marshal scheduled job payload: %w", err)
	}

	if err := s.db.InTx(ctx, func(repos store.Repos) error {
		return repos.Operations.Transition(ctx, op.ID, domain.APPROVED, domain.SCHEDULED, store.OpPatch{
			ScheduledAt: runUTC,
		})
	}); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return domain.Operation{}, "", s.conflictWithCurrentPhase(ctx, op.ID, op.Phase)
		}
		return domain.Operation{}, "", fmt.Errorf("ops: schedule transition %s: %w", op.ID, err)
	}

	jobID, err := enq.Enqueue(ctx, jobs.Job{
		Kind:        jobs.KindPublishScheduled,
		PayloadJSON: payloadBytes,
		DedupeKey:   ScheduledJobDedupeKey(op.ID),
	}, runUTC)
	if err != nil {
		return domain.Operation{}, "", fmt.Errorf("ops: enqueue publish_scheduled for %s: %w", op.ID, err)
	}

	actor := HumanActor(approval.Principal())
	detail := EventDetail{Channel: approval.Channel()}
	if err := s.updateLatestTransitionEvent(ctx, op.ID, domain.APPROVED, domain.SCHEDULED, actor, detail); err != nil {
		return domain.Operation{}, "", fmt.Errorf("ops: update schedule event %s: %w", op.ID, err)
	}

	// Release prepare-time quota reservation; the scheduled handler re-reserves at execution time (FR-094 AC1).
	if err := s.release(ctx, op.ID); err != nil {
		return domain.Operation{}, "", fmt.Errorf("ops: release prepare reservation for scheduled %s: %w", op.ID, err)
	}

	updated, err := s.db.Operations().Get(ctx, op.ID)
	if err != nil {
		return domain.Operation{}, "", fmt.Errorf("ops: reload scheduled operation %s: %w", op.ID, err)
	}

	if err := s.emitAudit(ctx, AuditEvent{
		At:          s.clk.Now().UTC(),
		PrincipalID: updated.PrincipalID,
		Actor:       actor,
		Action:      "operation.schedule",
		OpID:        updated.ID,
		FromPhase:   domain.APPROVED,
		ToPhase:     domain.SCHEDULED,
		Detail:      detail,
	}); err != nil {
		return domain.Operation{}, "", err
	}
	s.notifyResourceUpdated(ctx, updated.ID)
	return updated, jobID, nil
}

// CancelScheduled cancels a PREPARED, APPROVED, or SCHEDULED operation (scoped to principal if non-empty)
// and cancels any pending publish_scheduled job for that operation when sched is non-nil.
func (s *Service) CancelScheduled(
	ctx context.Context,
	principal, opID, actor, reason string,
	sched *jobs.Scheduler,
) (domain.Operation, error) {
	var (
		op  domain.Operation
		err error
	)
	if principal != "" {
		op, err = s.CancelForPrincipal(ctx, principal, opID, actor, reason)
	} else {
		op, err = s.Cancel(ctx, opID, actor, reason)
	}
	if err != nil {
		return domain.Operation{}, err
	}

	if sched != nil {
		recs, findErr := sched.FindByPayloadSubstr(ctx, jobs.KindPublishScheduled, op.ID)
		if findErr == nil {
			for _, rec := range recs {
				if rec.State == jobs.StatePending {
					_ = sched.Cancel(ctx, rec.ID)
				}
			}
		}
	}
	return op, nil
}
