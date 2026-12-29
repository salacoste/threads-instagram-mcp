package publish

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	// MaxRescheduleWindow is the maximum time past the original schedule_at that a
	// quota-blocked scheduled post may be rescheduled (STORY-14-03 AC4/AC5).
	MaxRescheduleWindow = 24 * time.Hour

	// DefaultMissedGrace is the default grace window after schedule_at before a late
	// scheduled publish job transitions to MISSED without calling Meta (STORY-21-02 / FR-203).
	DefaultMissedGrace = 60 * time.Minute

	// NotificationKindOperationFailed is emitted when an unattended scheduled operation fails.
	NotificationKindOperationFailed = "operation_failed"

	// NotificationKindOperationMissed is emitted when a scheduled operation misses its grace window.
	NotificationKindOperationMissed = "operation_missed"
)

// ScheduledDeps configures the publish_scheduled job handler created by NewScheduledHandler.
type ScheduledDeps struct {
	DB          *store.DB
	Exec        *Executor
	Guard       *quota.Guard
	Accounts    *accounts.Registry
	Codec       *confirm.StateCodec
	CodecFn     func(ctx context.Context) (*confirm.StateCodec, error)
	Enqueuer    jobs.Enqueuer
	Notifier    domain.Notifier
	AuditHook   ops.AuditHook
	AuditLog    *audit.Log
	MissedGrace time.Duration
	Clock       clock.Clock
}

// Resume executes or resumes a human-approved operation without ever creating a duplicate
// container when one is already persisted (STORY-14-03 AC2, AC3, T-14-03-9).
func (e *Executor) Resume(ctx context.Context, approval confirm.Approval) (domain.Operation, error) {
	if e == nil || e.db == nil || e.clk == nil {
		return domain.Operation{}, errs.New(errs.CodeInternal, "publish executor is not initialized")
	}

	// Invariant I2: verify unforgeable approval token before loading or calling Meta.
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

	// Invariant I2: exact match on op_id, payload_digest, and principal_id with 0 Meta calls on mismatch.
	if approval.OpID() != op.ID || approval.Digest() != op.PayloadDigest || approval.Principal() != op.PrincipalID {
		return domain.Operation{}, errs.New(errs.CodeConfirmationMismatch, "approval does not match operation digest or principal")
	}

	kind := domain.Kind(op.Kind)
	intent, err := decodeIntent(kind, op.IntentJSON)
	if err != nil {
		return domain.Operation{}, errs.New(errs.CodeInternal, fmt.Sprintf("publish: %v", err))
	}
	computedDigest, err := domain.PayloadDigest(intent)
	if err != nil || computedDigest != op.PayloadDigest {
		return domain.Operation{}, errs.New(errs.CodeConfirmationMismatch, "operation intent digest mismatch")
	}

	switch op.Phase {
	case domain.APPROVED:
		return e.Execute(ctx, approval)

	case domain.CONTAINER_CREATED:
		return e.resumeFromContainer(ctx, op, intent, false)

	case domain.CONTAINER_READY:
		return e.resumeFromContainer(ctx, op, intent, true)

	case domain.PUBLISHING:
		// Operation crashed or lost its lease during PUBLISHING: never create a second container
		// or blindly re-publish. Move to OUTCOME_UNKNOWN for Reconciler (NFR-REL-1, STORY-14-03 AC3).
		oe := outcomeUnknownOpError("operation resumed in PUBLISHING phase; awaiting reconcile")
		if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
			domain.PUBLISHING, domain.OUTCOME_UNKNOWN,
			store.OpPatch{ErrorJSON: encodeOpError(oe)},
			ops.EventDetail{Reason: "resumed_publishing", ErrorCode: oe.Code},
		); err != nil {
			if errors.Is(err, store.ErrConflict) {
				return e.db.Operations().Get(ctx, op.ID)
			}
			return domain.Operation{}, err
		}
		return e.db.Operations().Get(ctx, op.ID)

	case domain.OUTCOME_UNKNOWN, domain.PUBLISHED, domain.FAILED, domain.CANCELLED, domain.EXPIRED, domain.MISSED:
		return op, nil

	case domain.PREPARED, domain.SCHEDULED:
		return domain.Operation{}, errs.New(
			errs.CodeConflict,
			fmt.Sprintf("operation %s is in phase %s and cannot be resumed", op.ID, op.Phase),
			errs.WithDetails{"phase": string(op.Phase)},
		)

	default:
		return domain.Operation{}, errs.New(
			errs.CodeConflict,
			fmt.Sprintf("operation %s is in unknown phase %s", op.ID, op.Phase),
			errs.WithDetails{"phase": string(op.Phase)},
		)
	}
}

func (e *Executor) resumeFromContainer(
	ctx context.Context,
	op domain.Operation,
	intent domain.Intent,
	alreadyReady bool,
) (domain.Operation, error) {
	if igIntent, ok := intent.(domain.IGPostIntent); ok {
		return e.resumeIGFromContainer(ctx, op, igIntent, alreadyReady)
	}
	if e.api == nil || e.tokens == nil {
		return domain.Operation{}, errs.New(errs.CodeInternal, "publish executor is not initialized")
	}
	rec, err := ParseContainerRecord(op)
	if err != nil || strings.TrimSpace(rec.ContainerID) == "" {
		oe := OpError{
			Code:    string(errs.CodeInternal),
			Kind:    string(errs.CodeInternal),
			Message: "missing persisted container_id when resuming operation",
		}
		return e.failOp(ctx, op, op.Phase, oe, errs.New(errs.CodeInternal, oe.Message), op.ContainerIDsJSON)
	}

	kind := domain.Kind(op.Kind)
	var stagedIDs []string
	switch in := intent.(type) {
	case domain.PostIntent:
		stagedIDs = collectStagedIDs(in.Media)
	case domain.ReplyIntent:
		stagedIDs = collectStagedIDs(in.Media)
	case domain.ChainIntent, domain.DeletePostIntent, domain.DisconnectIntent,
		domain.HideReplyIntent, domain.IGPostIntent, domain.IGCommentReply,
		domain.IGCommentHide, domain.IGCommentDelete, domain.IGDMSend,
		domain.IGPrivateReply, domain.IGToggleComments, domain.IGDeleteMedia, domain.IGCollabRespond,
		domain.RepostIntent, domain.ReviewReplyIntent, domain.UnhideReplyIntent:
	}

	var resultOp domain.Operation
	var finalErr error

	useErr := e.tokens.UseAccount(ctx, op.PrincipalID, op.AccountID, func(ctx context.Context, acct domain.AccountRef, token string, _ []string) error {
		if !alreadyReady {
			if pollOE, pollErr := pollContainerUntilReady(
				ctx, e.api, e.clk, token, rec.ContainerID,
				e.pollInitial, e.pollMax, e.pollBudget,
				e.guard, op.AccountID, kind,
			); pollErr != nil {
				resultOp, finalErr = e.failOp(ctx, op, domain.CONTAINER_CREATED, pollOE, pollErr, op.ContainerIDsJSON)
				return nil
			}
			if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
				domain.CONTAINER_CREATED, domain.CONTAINER_READY,
				store.OpPatch{},
				ops.EventDetail{ContainerID: rec.ContainerID},
			); err != nil {
				return err
			}
		}

		// Invariant I3: persist PUBLISHING via CAS BEFORE calling ThreadsAPI.Publish.
		if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
			domain.CONTAINER_READY, domain.PUBLISHING,
			store.OpPatch{},
			ops.EventDetail{ContainerID: rec.ContainerID},
		); err != nil {
			return err
		}

		pubCtx, cancel := withClockTimeout(ctx, e.clk, e.publishTimeout)
		mediaID, pubErr := e.api.Publish(pubCtx, token, acct.MetaUserID, rec.ContainerID)
		cancel()

		if pubErr != nil {
			persistCtx := context.WithoutCancel(ctx)
			observeUpstreamError(persistCtx, e.guard, op.AccountID, kind, pubErr)

			if isUnknownOutcome(pubErr, pubCtx) {
				oe := outcomeUnknownOpError(pubErr.Error())
				if err := transitionAndRecord(persistCtx, e.db, e.clk, e.notifier, e.auditHook, op,
					domain.PUBLISHING, domain.OUTCOME_UNKNOWN,
					store.OpPatch{ErrorJSON: encodeOpError(oe)},
					ops.EventDetail{ContainerID: rec.ContainerID, ErrorCode: oe.Code},
				); err != nil {
					return err
				}
				reloaded, getErr := e.db.Operations().Get(persistCtx, op.ID)
				if getErr != nil {
					return getErr
				}
				resultOp = reloaded
				finalErr = nil
				return nil
			}

			resultOp, finalErr = e.failOp(persistCtx, op, domain.PUBLISHING, opErrorFromErr(pubErr), pubErr, "")
			return nil
		}

		permalink := fetchPermalinkBestEffort(ctx, e.api, token, mediaID)
		if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
			domain.PUBLISHING, domain.PUBLISHED,
			store.OpPatch{MediaID: mediaID, Permalink: permalink},
			ops.EventDetail{ContainerID: rec.ContainerID, MediaID: mediaID},
		); err != nil {
			return err
		}
		applyQuotaPhase(ctx, e.quota, op.ID, domain.PUBLISHED)
		markStagedPublished(ctx, e.media, e.clk, stagedIDs)

		reloaded, getErr := e.db.Operations().Get(ctx, op.ID)
		if getErr != nil {
			return getErr
		}
		resultOp = reloaded
		finalErr = nil
		return nil
	})
	if useErr != nil {
		return e.failOp(context.WithoutCancel(ctx), op, op.Phase, opErrorFromErr(useErr), useErr, op.ContainerIDsJSON)
	}
	return resultOp, finalErr
}

// NewScheduledHandler builds the jobs.Handler for KindPublishScheduled (STORY-14-03).
func NewScheduledHandler(deps ScheduledDeps) jobs.Handler {
	clk := deps.Clock
	if clk == nil {
		clk = clock.Real{}
	}
	missedGrace := deps.MissedGrace
	if missedGrace <= 0 {
		missedGrace = DefaultMissedGrace
	}

	return func(ctx context.Context, rec jobs.Record) jobs.Result {
		if deps.DB == nil || deps.Exec == nil {
			return jobs.Fail(errs.New(errs.CodeInternal, "scheduled handler dependencies are not initialized"))
		}

		var payload ops.ScheduledJobPayload
		if err := json.Unmarshal(rec.PayloadJSON, &payload); err != nil || strings.TrimSpace(payload.OpID) == "" {
			return jobs.Fail(errs.InvalidArgument("payload", "invalid publish_scheduled job payload"))
		}

		op, err := deps.DB.Operations().Get(ctx, payload.OpID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return jobs.Done()
			}
			return jobs.Retry(err)
		}

		// Step 1: terminal operations (including CANCELLED) are no-ops with zero Meta calls.
		if op.Phase.IsTerminal() {
			return jobs.Done()
		}

		now := clk.Now().UTC()
		codec, codecErr := resolveScheduledCodec(ctx, deps)
		if codecErr != nil {
			return jobs.Retry(codecErr)
		}

		// Step 2: if already past SCHEDULED (worker crashed / lease expired mid-publish),
		// re-open the grant and resume without creating a second container.
		switch op.Phase {
		case domain.APPROVED, domain.CONTAINER_CREATED, domain.CONTAINER_READY, domain.PUBLISHING:
			approval, openErr := confirm.OpenScheduled(codec, payload.Grant, op, now)
			if openErr != nil {
				if op.Phase == domain.APPROVED || op.Phase == domain.CONTAINER_CREATED {
					oe := opErrorFromErr(openErr)
					_, _ = deps.Exec.failOp(ctx, op, op.Phase, oe, openErr, op.ContainerIDsJSON)
					notifyOpFailed(ctx, deps.Notifier, op.ID, oe)
				}
				return jobs.Done()
			}
			return runResumeAndFinalize(ctx, deps, clk, op, approval)

		case domain.OUTCOME_UNKNOWN:
			enqueueReconcileBestEffort(ctx, deps.Enqueuer, op.ID, now)
			return jobs.Done()

		case domain.SCHEDULED:
			// Proceed to scheduled pre-flight checks below.

		case domain.PREPARED, domain.PUBLISHED, domain.FAILED, domain.CANCELLED, domain.EXPIRED, domain.MISSED:
			return jobs.Done()

		default:
			return jobs.Fail(errs.New(errs.CodeConflict, fmt.Sprintf("unexpected phase %s for scheduled job", op.Phase)))
		}

		// Step 2b: late-job MISSED guard (STORY-21-02 / FR-203).
		// Use the later of rec.RunAt and op.ScheduledAt so quota-rescheduled jobs are judged
		// against their rescheduled slot while overdue jobs past dueAt + missedGrace transition
		// to terminal MISSED with zero Meta HTTP calls.
		dueAt := rec.RunAt.UTC()
		if schedAt := op.ScheduledAt.UTC(); !schedAt.IsZero() && (dueAt.IsZero() || schedAt.After(dueAt)) {
			dueAt = schedAt
		}
		if !dueAt.IsZero() && now.After(dueAt.Add(missedGrace)) {
			missScheduledOp(ctx, deps, clk, op, dueAt, now, missedGrace)
			return jobs.Done()
		}

		// Step 3: re-open and verify ScheduledGrant (HMAC, op_id, digest, principal, expiry).
		approval, openErr := confirm.OpenScheduled(codec, payload.Grant, op, now)
		if openErr != nil {
			oe := opErrorFromErr(openErr)
			failScheduledOp(ctx, deps, clk, op, oe)
			return jobs.Done()
		}

		// Step 4: check account status & token health (triggers refresh if due).
		if deps.Accounts != nil {
			acct, acctErr := deps.Accounts.Get(ctx, op.PrincipalID, op.AccountID)
			if acctErr != nil {
				oe := opErrorFromErr(acctErr)
				failScheduledOp(ctx, deps, clk, op, oe)
				return jobs.Done()
			}
			switch acct.Status {
			case accounts.StatusReauthRequired:
				err := errs.New(errs.CodeReauthRequired, "account requires re-authentication before scheduled publish")
				failScheduledOp(ctx, deps, clk, op, opErrorFromErr(err))
				return jobs.Done()
			case accounts.StatusIneligible, accounts.StatusDisconnected:
				err := errs.New(errs.CodeAccountIneligible, "account is ineligible for scheduled publish")
				failScheduledOp(ctx, deps, clk, op, opErrorFromErr(err))
				return jobs.Done()
			}

			useErr := deps.Accounts.Use(ctx, op.PrincipalID, acct.Ref(), func(context.Context, accounts.Token) error {
				return nil
			})
			if useErr != nil {
				if e, ok := errs.As(useErr); ok && e.Retryable {
					return jobs.Retry(useErr)
				}
				failScheduledOp(ctx, deps, clk, op, opErrorFromErr(useErr))
				return jobs.Done()
			}
		}

		// Step 5: re-reserve quota through Guard; reschedule up to schedule_at + 24h on quota/circuit block.
		if deps.Guard != nil {
			if bucket, hasBucket := BucketForKind(domain.Kind(op.Kind)); hasBucket {
				// Clear any prior prepare-time released row for this op so Ledger.Reserve
				// creates a fresh active reservation at execution time (FR-094 AC1).
				_, _ = deps.DB.SQL().ExecContext(ctx,
					`DELETE FROM quota_ledger WHERE op_id = ? AND bucket = ? AND state = 'released'`,
					op.ID, string(bucket),
				)
				if _, qErr := deps.Guard.Reserve(ctx, op.AccountID, bucket, op.ID); qErr != nil {
					if e, ok := errs.As(qErr); ok && (e.Code == errs.CodeQuotaExceeded || e.Code == errs.CodeCircuitOpen) {
						resetsAt := parseResetsAt(e.Details)
						baseAt := op.ScheduledAt.UTC()
						if baseAt.IsZero() {
							baseAt = now
						}
						windowEnd := baseAt.Add(MaxRescheduleWindow)
						if !resetsAt.IsZero() && !resetsAt.After(windowEnd) {
							recordRescheduledEvent(ctx, deps.DB, now, op.ID, resetsAt)
							return jobs.RescheduleAt(resetsAt, qErr)
						}
						oe := OpError{
							Code:      string(errs.CodeQuotaExceeded),
							Kind:      string(errs.CodeQuotaExceeded),
							Message:   "scheduled publish exceeded 24h quota reschedule window",
							Hint:      e.Hint,
							Retryable: false,
							Details: map[string]any{
								"reason": "reschedule_window_exceeded",
								"bucket": string(bucket),
							},
						}
						failScheduledOp(ctx, deps, clk, op, oe)
						return jobs.Done()
					}
					return jobs.Retry(qErr)
				}
			}
		}

		// Step 6: transition SCHEDULED -> APPROVED and run Executor.Resume.
		if err := transitionAndRecord(ctx, deps.DB, clk, deps.Notifier, deps.AuditHook, op,
			domain.SCHEDULED, domain.APPROVED,
			store.OpPatch{},
			ops.EventDetail{Channel: string(confirm.ChannelScheduled)},
		); err != nil {
			if errors.Is(err, store.ErrConflict) {
				// Operation may have been cancelled concurrently right before execution.
				applyQuotaPhase(ctx, deps.Exec.quota, op.ID, domain.CANCELLED)
				return jobs.Done()
			}
			applyQuotaPhase(ctx, deps.Exec.quota, op.ID, domain.CANCELLED)
			return jobs.Retry(err)
		}

		return runResumeAndFinalize(ctx, deps, clk, op, approval)
	}
}

func runResumeAndFinalize(
	ctx context.Context,
	deps ScheduledDeps,
	clk clock.Clock,
	op domain.Operation,
	approval confirm.Approval,
) jobs.Result {
	resOp, execErr := deps.Exec.Resume(ctx, approval)
	if resOp.Phase == domain.OUTCOME_UNKNOWN {
		enqueueReconcileBestEffort(ctx, deps.Enqueuer, op.ID, clk.Now().UTC())
		return jobs.Done()
	}
	if execErr != nil {
		if resOp.Phase == domain.FAILED {
			oe, ok := ParseOpError(resOp)
			if !ok {
				oe = opErrorFromErr(execErr)
			}
			notifyOpFailed(ctx, deps.Notifier, op.ID, oe)
			return jobs.Done()
		}
		return jobs.Retry(execErr)
	}
	return jobs.Done()
}

func failScheduledOp(ctx context.Context, deps ScheduledDeps, clk clock.Clock, op domain.Operation, oe OpError) {
	// FSM path for pre-container failure of a SCHEDULED op: SCHEDULED -> APPROVED -> FAILED.
	_ = transitionAndRecord(ctx, deps.DB, clk, deps.Notifier, deps.AuditHook, op,
		domain.SCHEDULED, domain.APPROVED,
		store.OpPatch{},
		ops.EventDetail{Channel: string(confirm.ChannelScheduled)},
	)
	_ = transitionAndRecord(ctx, deps.DB, clk, deps.Notifier, deps.AuditHook, op,
		domain.APPROVED, domain.FAILED,
		store.OpPatch{ErrorJSON: encodeOpError(oe)},
		ops.EventDetail{ErrorCode: oe.Code},
	)
	if deps.Exec != nil {
		applyQuotaPhase(ctx, deps.Exec.quota, op.ID, domain.FAILED)
	}
	notifyOpFailed(ctx, deps.Notifier, op.ID, oe)
}

func missScheduledOp(
	ctx context.Context,
	deps ScheduledDeps,
	clk clock.Clock,
	op domain.Operation,
	dueAt, now time.Time,
	missedGrace time.Duration,
) {
	graceMinutes := int(missedGrace / time.Minute)
	lateBySeconds := int64(now.Sub(dueAt) / time.Second)
	oe := OpError{
		Code:      "missed",
		Kind:      "missed",
		Message:   fmt.Sprintf("scheduled publish missed its %dm grace window (due %s, claimed %s)", graceMinutes, dueAt.UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339)),
		Hint:      "Reschedule the post manually if you still want it published.",
		Retryable: false,
		Details: map[string]any{
			"reason":               "missed_grace_exceeded",
			"scheduled_at":         dueAt.UTC().Format(time.RFC3339),
			"missed_grace_minutes": graceMinutes,
			"late_by_seconds":      lateBySeconds,
		},
	}
	if err := transitionAndRecord(ctx, deps.DB, clk, deps.Notifier, deps.AuditHook, op,
		domain.SCHEDULED, domain.MISSED,
		store.OpPatch{ErrorJSON: encodeOpError(oe)},
		ops.EventDetail{Reason: "missed_grace_exceeded", ErrorCode: oe.Code},
	); err != nil {
		return
	}
	if deps.Exec != nil {
		applyQuotaPhase(ctx, deps.Exec.quota, op.ID, domain.MISSED)
	}
	auditLog := deps.AuditLog
	if auditLog == nil && deps.DB != nil {
		auditLog = audit.NewLog(deps.DB, audit.WithClock(clk))
	}
	if auditLog != nil {
		_, _ = auditLog.Append(ctx, audit.Entry{
			At:          now,
			PrincipalID: op.PrincipalID,
			Actor:       ops.ActorSystem,
			Action:      audit.ActionPublishMissed,
			Target:      op.ID,
			Detail: map[string]any{
				"op_id":                op.ID,
				"kind":                 op.Kind,
				"account_id":           op.AccountID,
				"scheduled_at":         dueAt.UTC().Format(time.RFC3339),
				"missed_grace_minutes": graceMinutes,
				"late_by_seconds":      lateBySeconds,
			},
		})
	}
	if deps.Notifier != nil {
		_ = deps.Notifier.Notify(ctx, domain.Notification{
			Kind:    NotificationKindOperationMissed,
			OpID:    op.ID,
			Message: oe.Message,
		})
	}
}

func notifyOpFailed(ctx context.Context, notifier domain.Notifier, opID string, oe OpError) {
	if notifier == nil {
		return
	}
	msg := oe.Message
	if msg == "" {
		msg = "scheduled operation failed"
	}
	_ = notifier.Notify(ctx, domain.Notification{
		Kind:    NotificationKindOperationFailed,
		OpID:    opID,
		Message: msg,
	})
}

func resolveScheduledCodec(ctx context.Context, deps ScheduledDeps) (*confirm.StateCodec, error) {
	if deps.CodecFn != nil {
		return deps.CodecFn(ctx)
	}
	if deps.Codec != nil {
		return deps.Codec, nil
	}
	return nil, errs.New(errs.CodeInternal, "scheduled grant codec is not configured")
}

func parseResetsAt(details map[string]any) time.Time {
	if details == nil {
		return time.Time{}
	}
	raw, ok := details["resets_at"]
	if !ok {
		return time.Time{}
	}
	switch v := raw.(type) {
	case time.Time:
		return v.UTC()
	case string:
		if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
			return t.UTC()
		}
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

func recordRescheduledEvent(ctx context.Context, db *store.DB, at time.Time, opID string, until time.Time) {
	if db == nil {
		return
	}
	detailBytes, err := json.Marshal(map[string]any{
		"reason": "rescheduled",
		"until":  until.UTC().Format(time.RFC3339),
	})
	if err != nil {
		return
	}
	_, _ = db.SQL().ExecContext(ctx,
		`INSERT INTO operation_events (op_id, at, from_phase, to_phase, actor, detail_json) VALUES (?, ?, ?, ?, ?, ?)`,
		opID, at.UTC().Format(sortableTimeLayout), string(domain.SCHEDULED), string(domain.SCHEDULED), ops.ActorSystem, string(detailBytes),
	)
}

func enqueueReconcileBestEffort(ctx context.Context, enq jobs.Enqueuer, opID string, runAt time.Time) {
	if enq == nil || opID == "" {
		return
	}
	_, _ = EnqueueReconcileJob(ctx, enq, opID, runAt)
}
