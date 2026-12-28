package media

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
)

// ReleaseJobPayload is the JSON payload stored in a KindMediaRelease job.
type ReleaseJobPayload struct {
	StagedMediaID string `json:"staged_media_id"`
	PrincipalID   string `json:"principal_id,omitempty"`
}

// ReleaseJobDedupeKey returns the idempotent deduplication key for a media_release job.
func ReleaseJobDedupeKey(stagedMediaID string) string {
	return "media_release:" + stagedMediaID
}

// EnqueueReleaseJob enqueues an idempotent KindMediaRelease job due at runAt.
func EnqueueReleaseJob(ctx context.Context, enq jobs.Enqueuer, principalID, stagedMediaID string, runAt time.Time) (jobs.JobID, error) {
	if enq == nil {
		return "", errs.New(errs.CodeInternal, "job enqueuer is not configured")
	}
	if strings.TrimSpace(stagedMediaID) == "" {
		return "", errs.InvalidArgument("staged_media_id", "staged_media_id is required")
	}
	payloadBytes, err := json.Marshal(ReleaseJobPayload{
		StagedMediaID: stagedMediaID,
		PrincipalID:   principalID,
	})
	if err != nil {
		return "", fmt.Errorf("media: marshal release job payload: %w", err)
	}
	return enq.Enqueue(ctx, jobs.Job{
		Kind:        jobs.KindMediaRelease,
		PayloadJSON: payloadBytes,
		DedupeKey:   ReleaseJobDedupeKey(stagedMediaID),
	}, runAt.UTC())
}

// NewReleaseHandler returns a jobs.Handler that releases a staged media item via stager
// on a KindMediaRelease job (STORY-14-04 AC4, AC5).
func NewReleaseHandler(stager *Stager) jobs.Handler {
	return func(ctx context.Context, rec jobs.Record) jobs.Result {
		if stager == nil {
			return jobs.Fail(errs.New(errs.CodeInternal, "media stager is not configured"))
		}

		var payload ReleaseJobPayload
		if err := json.Unmarshal(rec.PayloadJSON, &payload); err != nil || strings.TrimSpace(payload.StagedMediaID) == "" {
			return jobs.Fail(errs.InvalidArgument("payload", "invalid media_release job payload"))
		}

		principalID := strings.TrimSpace(payload.PrincipalID)
		if principalID == "" {
			item, _, err := stager.loadByID(ctx, payload.StagedMediaID)
			if err != nil {
				if e, ok := errs.As(err); ok && e.Code == errs.CodeNotFound {
					return jobs.Done()
				}
				return jobs.Retry(err)
			}
			principalID = item.PrincipalID
		}

		if err := stager.Release(ctx, principalID, payload.StagedMediaID); err != nil {
			if e, ok := errs.As(err); ok && e.Code == errs.CodeNotFound {
				return jobs.Done()
			}
			return jobs.Retry(err)
		}
		return jobs.Done()
	}
}
