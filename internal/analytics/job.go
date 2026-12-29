package analytics

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
)

// AccountWithPrincipal pairs an AccountTarget with its owning principal_id for background jobs.
type AccountWithPrincipal struct {
	PrincipalID string
	Account     AccountTarget
}

// AccountLister enumerates active accounts eligible for periodic analytics snapshots.
type AccountLister interface {
	ListActiveAccounts(ctx context.Context) ([]AccountWithPrincipal, error)
}

// PeriodicRunSummary reports the outcome of one periodic analytics snapshot pass.
type PeriodicRunSummary struct {
	Attempted    int      `json:"attempted"`
	Succeeded    int      `json:"succeeded"`
	Failed       int      `json:"failed"`
	APICallsMade int      `json:"api_calls_made"`
	Errors       []string `json:"errors,omitempty"`
}

// SnapshotJobPayload is the optional JSON payload for a JobKindAnalyticsSnapshot job.
// When AccountID is non-empty, only that single account is captured; when empty,
// all active accounts returned by AccountLister are captured.
type SnapshotJobPayload struct {
	PrincipalID        string `json:"principal_id,omitempty"`
	AccountID          string `json:"account_id,omitempty"`
	Handle             string `json:"handle,omitempty"`
	Platform           string `json:"platform,omitempty"`
	MetaUserID         string `json:"meta_user_id,omitempty"`
	IncludeRecentMedia *int   `json:"include_recent_media,omitempty"`
}

// RunPeriodicSnapshots captures a snapshot for every active account returned by lister.
// Individual account errors are recorded without aborting remaining accounts so one
// revoked or rate-limited account cannot starve other accounts.
func RunPeriodicSnapshots(
	ctx context.Context,
	collector *Collector,
	lister AccountLister,
	includeRecentMedia int,
) (PeriodicRunSummary, error) {
	if collector == nil {
		return PeriodicRunSummary{}, errs.New(errs.CodeUnavailable, "analytics collector is not configured")
	}
	if lister == nil {
		return PeriodicRunSummary{}, errs.New(errs.CodeUnavailable, "analytics account lister is not configured")
	}

	accts, err := lister.ListActiveAccounts(ctx)
	if err != nil {
		return PeriodicRunSummary{}, fmt.Errorf("analytics: list active accounts: %w", err)
	}

	var summary PeriodicRunSummary
	for _, item := range accts {
		if ctx.Err() != nil {
			return summary, ctx.Err()
		}
		summary.Attempted++
		_, calls, capErr := collector.CaptureAccount(ctx, item.PrincipalID, item.Account, includeRecentMedia)
		summary.APICallsMade += calls
		if capErr != nil {
			summary.Failed++
			summary.Errors = append(summary.Errors, fmt.Sprintf("%s/%s: %v", item.Account.Platform, item.Account.AccountID, capErr))
			continue
		}
		summary.Succeeded++
	}
	return summary, nil
}

// NewSnapshotJobHandler constructs a jobs.Handler for JobKindAnalyticsSnapshot that plugs
// directly into internal/jobs.Scheduler (supporting SQLite WAL leases and PG17 FOR UPDATE SKIP LOCKED).
func NewSnapshotJobHandler(
	collector *Collector,
	lister AccountLister,
	defaultRecentMedia int,
) jobs.Handler {
	return func(ctx context.Context, rec jobs.Record) jobs.Result {
		if collector == nil {
			return jobs.Fail(errs.New(errs.CodeUnavailable, "analytics collector is not configured"))
		}

		var payload SnapshotJobPayload
		if len(rec.PayloadJSON) > 0 && string(rec.PayloadJSON) != "null" {
			if err := json.Unmarshal(rec.PayloadJSON, &payload); err != nil {
				return jobs.Fail(errs.InvalidArgument("payload", fmt.Sprintf("invalid snapshot job payload: %v", err)))
			}
		}

		mediaCap := defaultRecentMedia
		if payload.IncludeRecentMedia != nil {
			mediaCap = *payload.IncludeRecentMedia
		}

		// Targeted single-account snapshot job.
		if strings.TrimSpace(payload.AccountID) != "" {
			_, _, err := collector.CaptureAccount(ctx, payload.PrincipalID, AccountTarget{
				AccountID:  payload.AccountID,
				Handle:     payload.Handle,
				Platform:   payload.Platform,
				MetaUserID: payload.MetaUserID,
			}, mediaCap)
			if err != nil {
				if e, ok := errs.As(err); ok && !e.Retryable {
					return jobs.Fail(err)
				}
				return jobs.Retry(err)
			}
			return jobs.Done()
		}

		// Fleet-wide periodic snapshot pass.
		summary, err := RunPeriodicSnapshots(ctx, collector, lister, mediaCap)
		if err != nil {
			return jobs.Retry(err)
		}
		if summary.Attempted > 0 && summary.Succeeded == 0 && summary.Failed > 0 {
			return jobs.Retry(fmt.Errorf("analytics: all %d snapshot captures failed: %s", summary.Failed, strings.Join(summary.Errors, "; ")))
		}
		return jobs.Done()
	}
}
