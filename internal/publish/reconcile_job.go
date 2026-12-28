package publish

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
)

// ReconcileJobPayload is the JSON payload stored in a KindReconcile job.
type ReconcileJobPayload struct {
	OpID string `json:"op_id"`
}

// ReconcileJobDedupeKey returns the idempotent deduplication key for a reconcile job.
func ReconcileJobDedupeKey(opID string) string {
	return "reconcile:" + opID
}

// EnqueueReconcileJob enqueues an idempotent KindReconcile job for opID at runAt.
func EnqueueReconcileJob(ctx context.Context, enq jobs.Enqueuer, opID string, runAt time.Time) (jobs.JobID, error) {
	if enq == nil {
		return "", errs.New(errs.CodeInternal, "job enqueuer is not configured")
	}
	if strings.TrimSpace(opID) == "" {
		return "", errs.InvalidArgument("op_id", "op_id is required")
	}
	payloadBytes, err := json.Marshal(ReconcileJobPayload{OpID: opID})
	if err != nil {
		return "", fmt.Errorf("publish: marshal reconcile job payload: %w", err)
	}
	return enq.Enqueue(ctx, jobs.Job{
		Kind:        jobs.KindReconcile,
		PayloadJSON: payloadBytes,
		DedupeKey:   ReconcileJobDedupeKey(opID),
	}, runAt.UTC())
}

// NewReconcileHandler wraps Reconciler.ReconcileOne as a persistent jobs.Handler (STORY-14-04).
// Transient failures return jobs.Retry so the scheduler drives exponential backoff; on the
// final attempt the operation remains OUTCOME_UNKNOWN and reconcile_exhausted is notified.
func NewReconcileHandler(rec *Reconciler) jobs.Handler {
	return func(ctx context.Context, jobRec jobs.Record) jobs.Result {
		if rec == nil {
			return jobs.Fail(errs.New(errs.CodeInternal, "reconciler is not configured"))
		}
		var payload ReconcileJobPayload
		if err := json.Unmarshal(jobRec.PayloadJSON, &payload); err != nil || strings.TrimSpace(payload.OpID) == "" {
			return jobs.Fail(errs.InvalidArgument("payload", "invalid reconcile job payload"))
		}

		op, err := rec.ReconcileOne(ctx, payload.OpID)
		if err != nil {
			if e, ok := errs.As(err); ok && e.Code == errs.CodeNotFound {
				return jobs.Done()
			}
			return jobs.Retry(err)
		}

		if op.Phase == domain.OUTCOME_UNKNOWN {
			// If this was the job's final attempt and Reconciler.selfLoopReconcile did not yet
			// emit reconcile_exhausted (e.g. job MaxAttempts < rec.maxAttempts), emit it once now.
			if jobRec.MaxAttempts > 0 && jobRec.Attempts >= jobRec.MaxAttempts && op.Attempts < rec.maxAttempts && rec.notifier != nil {
				_ = rec.notifier.Notify(ctx, domain.Notification{
					Kind:    NotificationKindReconcileExhausted,
					OpID:    op.ID,
					Message: fmt.Sprintf("reconciliation exhausted after %d attempts for operation %s; inspect manually before retrying", jobRec.Attempts, op.ID),
				})
			}
			return jobs.Retry(errs.New(errs.CodeUnavailable, fmt.Sprintf("reconcile for %s still OUTCOME_UNKNOWN", op.ID)))
		}

		return jobs.Done()
	}
}

// StartupSweep transitions stuck PUBLISHING operations older than publish_timeout to
// OUTCOME_UNKNOWN and enqueues one deduplicated KindReconcile job per OUTCOME_UNKNOWN
// operation (STORY-14-04 AC1, AC2).
func StartupSweep(ctx context.Context, rec *Reconciler, enq jobs.Enqueuer) (int, error) {
	if rec == nil || rec.db == nil || rec.clk == nil {
		return 0, errs.New(errs.CodeInternal, "reconciler is not initialized")
	}
	if enq == nil {
		return 0, errs.New(errs.CodeInternal, "job enqueuer is not initialized")
	}

	if _, err := rec.SweepStuck(ctx); err != nil {
		return 0, err
	}

	now := rec.clk.Now().UTC()
	unknownOps, err := rec.listOutcomeUnknown(ctx, now)
	if err != nil {
		return 0, err
	}

	enqueued := 0
	for _, op := range unknownOps {
		if op.Attempts >= rec.maxAttempts {
			continue
		}
		if _, err := EnqueueReconcileJob(ctx, enq, op.ID, now); err != nil {
			return enqueued, err
		}
		enqueued++
	}
	return enqueued, nil
}
