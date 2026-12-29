package publish

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// ApprovedJobPayload is the JSON payload persisted in a jobs.KindExecuteApproved job (STORY-12-03).
type ApprovedJobPayload struct {
	OpID  string                 `json:"op_id"`
	Grant confirm.ScheduledGrant `json:"grant"`
}

// ApprovedDeps configures the execute_approved job handler created by NewApprovedHandler.
type ApprovedDeps struct {
	DB        *store.DB
	Ops       *ops.Service
	Exec      *Executor
	Enqueuer  jobs.Enqueuer
	Notifier  domain.Notifier
	AuditHook ops.AuditHook
	Codec     *confirm.StateCodec
	CodecFn   func(ctx context.Context) (*confirm.StateCodec, error)
	GrantKey  func(ctx context.Context) ([]byte, error)
	Clock     clock.Clock
}

// NewApprovedHandler builds the jobs.Handler for jobs.KindExecuteApproved (STORY-12-03).
// It verifies the sealed approval grant via confirm.OpenApproved (rule R5), schedules the
// operation if op.ScheduledAt is in the future, or executes/resumes it via Executor.Resume
// and notifies on failure.
func NewApprovedHandler(deps ApprovedDeps) jobs.Handler {
	clk := deps.Clock
	if clk == nil {
		clk = clock.Real{}
	}

	return func(ctx context.Context, rec jobs.Record) jobs.Result {
		if deps.DB == nil || deps.Exec == nil {
			return jobs.Fail(errs.New(errs.CodeInternal, "approved handler dependencies are not initialized"))
		}

		var payload ApprovedJobPayload
		if err := json.Unmarshal(rec.PayloadJSON, &payload); err != nil || strings.TrimSpace(payload.OpID) == "" {
			return jobs.Fail(errs.InvalidArgument("payload", "invalid execute_approved job payload"))
		}

		op, err := deps.DB.Operations().Get(ctx, payload.OpID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return jobs.Done()
			}
			return jobs.Retry(err)
		}

		// Terminal operations are no-ops with zero Meta calls.
		if op.Phase.IsTerminal() {
			return jobs.Done()
		}

		now := clk.Now().UTC()
		switch op.Phase {
		case domain.OUTCOME_UNKNOWN:
			enqueueReconcileBestEffort(ctx, deps.Enqueuer, op.ID, now)
			return jobs.Done()
		case domain.SCHEDULED:
			return jobs.Done()
		case domain.PREPARED:
			return jobs.Fail(errs.New(errs.CodeConflict, fmt.Sprintf("operation %s is still PREPARED and cannot be executed", op.ID)))
		case domain.APPROVED, domain.CONTAINER_CREATED, domain.CONTAINER_READY, domain.PUBLISHING:
			// Proceed below.
		case domain.PUBLISHED, domain.FAILED, domain.CANCELLED, domain.EXPIRED, domain.MISSED:
			return jobs.Done()
		default:
			return jobs.Fail(errs.New(errs.CodeConflict, fmt.Sprintf("unexpected phase %s for execute_approved job", op.Phase)))
		}

		codec, codecErr := resolveApprovedCodec(ctx, deps)
		if codecErr != nil {
			return jobs.Retry(codecErr)
		}

		approval, openErr := confirm.OpenApproved(codec, payload.Grant, op, now)
		if openErr != nil {
			if op.Phase == domain.APPROVED || op.Phase == domain.CONTAINER_CREATED {
				oe := opErrorFromErr(openErr)
				_, _ = deps.Exec.failOp(ctx, op, op.Phase, oe, openErr, op.ContainerIDsJSON)
				notifyOpFailed(ctx, deps.Notifier, op.ID, oe)
			}
			return jobs.Done()
		}

		// If the approved operation is scheduled for the future, move APPROVED -> SCHEDULED
		// and enqueue publish_scheduled without making any Meta call yet (STORY-12-03 AC3).
		if op.Phase == domain.APPROVED && !op.ScheduledAt.IsZero() && op.ScheduledAt.UTC().After(now) {
			if deps.Ops == nil || deps.Enqueuer == nil {
				return jobs.Fail(errs.New(errs.CodeInternal, "ops service and job enqueuer are required to schedule approved operations"))
			}
			if _, _, err := deps.Ops.Schedule(ctx, approval, op.ScheduledAt.UTC(), codec, deps.Enqueuer); err != nil {
				if e, ok := errs.As(err); ok && e.Retryable {
					return jobs.Retry(err)
				}
				oe := opErrorFromErr(err)
				_, _ = deps.Exec.failOp(ctx, op, domain.APPROVED, oe, err, "")
				notifyOpFailed(ctx, deps.Notifier, op.ID, oe)
				return jobs.Done()
			}
			return jobs.Done()
		}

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
}

func resolveApprovedCodec(ctx context.Context, deps ApprovedDeps) (*confirm.StateCodec, error) {
	if deps.CodecFn != nil {
		return deps.CodecFn(ctx)
	}
	if deps.Codec != nil {
		return deps.Codec, nil
	}
	if deps.GrantKey != nil {
		key, err := deps.GrantKey(ctx)
		if err != nil {
			return nil, err
		}
		if len(key) == 0 {
			return nil, errs.New(errs.CodeInternal, "approved grant key is empty")
		}
		c := confirm.NewStateCodec(key)
		return &c, nil
	}
	return nil, errs.New(errs.CodeInternal, "approved grant codec is not configured")
}
