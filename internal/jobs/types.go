// Package jobs implements a persistent SQLite lease-based background job scheduler
// driven by an injected clock.Clock seam (EPIC-14, STORY-14-01).
package jobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
)

// Kind identifies a registered background job type.
type Kind string

const (
	KindPublishScheduled Kind = "publish_scheduled"
	KindExecuteApproved  Kind = "execute_approved"
	KindReconcile        Kind = "reconcile"
	KindMediaRelease     Kind = "media_release"
	KindWebhookProcess     Kind = "webhook_process"
	KindRetentionPrune     Kind = "retention_prune"
	KindIntelWatchlistPoll Kind = "intel_watchlist_poll"
	KindCRMResume          Kind = "crm.resume"
	KindCRMOutbox          Kind = "crm.outbox"
	KindIntelTrendRadar    Kind = "intel.trend_radar"
)

// State identifies the persistence state of a job row in the jobs table.
type State string

const (
	StatePending   State = "pending"
	StateRunning   State = "running"
	StateDone      State = "done"
	StateFailed    State = "failed"
	StateCancelled State = "cancelled"
)

// JobID is the unique identifier of a scheduled job row.
type JobID string

// Job describes a job to enqueue into the scheduler.
type Job struct {
	Kind        Kind
	PayloadJSON json.RawMessage
	MaxAttempts int
	DedupeKey   string
}

// Record is a persisted job row loaded from SQLite.
type Record struct {
	ID          JobID
	Kind        Kind
	PayloadJSON json.RawMessage
	RunAt       time.Time
	State       State
	Attempts    int
	MaxAttempts int
	LeaseOwner  string
	LeaseUntil  time.Time
	LastError   string
	DedupeKey   string
}

// Outcome classifies how the scheduler should finalize a leased job after its handler returns.
type Outcome int

const (
	OutcomeDone Outcome = iota
	OutcomeRetry
	OutcomeReschedule
	OutcomeFail
)

// Result is returned by a job Handler to instruct the scheduler on the job's next state.
type Result struct {
	Outcome Outcome
	RunAt   time.Time
	Err     error
}

// Done marks the job completed successfully.
func Done() Result {
	return Result{Outcome: OutcomeDone}
}

// Retry schedules the job for another attempt with exponential backoff, or marks it failed
// once Attempts reaches MaxAttempts.
func Retry(err error) Result {
	return Result{Outcome: OutcomeRetry, Err: err}
}

// RescheduleAt returns the job to pending state at the given time without consuming an attempt.
func RescheduleAt(at time.Time, err error) Result {
	return Result{Outcome: OutcomeReschedule, RunAt: at.UTC(), Err: err}
}

// Fail marks the job terminally failed without further retries.
func Fail(err error) Result {
	return Result{Outcome: OutcomeFail, Err: err}
}

// Handler executes one leased job record and returns its Result.
type Handler func(ctx context.Context, rec Record) Result

// Config configures lease duration, heartbeat cadence, retry backoff, and polling behavior.
type Config struct {
	Lease        time.Duration
	Heartbeat    time.Duration
	BackoffBase  time.Duration
	BackoffMax   time.Duration
	MaxAttempts  int
	PollInterval time.Duration
	OwnerID      string
	Logger       *slog.Logger
}

// DefaultOwnerID generates a unique per-instance lease owner identifier in the form
// <hostname>/<pid>/<random 64-bit hex> (STORY-18-03).
func DefaultOwnerID(ids idgen.IDGen) string {
	host, err := os.Hostname()
	if err != nil || strings.TrimSpace(host) == "" {
		host = "unknown"
	}
	var rnd [8]byte
	var suffix string
	if _, err := rand.Read(rnd[:]); err == nil {
		suffix = hex.EncodeToString(rnd[:])
	} else if ids != nil {
		suffix = ids.New("worker")
	} else {
		suffix = "0000000000000000"
	}
	return fmt.Sprintf("%s/%d/%s", host, os.Getpid(), suffix)
}

const (
	defaultLease        = 2 * time.Minute
	defaultHeartbeat    = 1 * time.Minute
	defaultBackoffBase  = 30 * time.Second
	defaultBackoffMax   = 15 * time.Minute
	defaultMaxAttempts  = 5
	defaultPollInterval = 1 * time.Second
)

// DefaultConfig returns the standard scheduler configuration (index-b A3):
// Lease 2m, Heartbeat 1m, BackoffBase 30s doubling capped at 15m, MaxAttempts 5, PollInterval 1s.
func DefaultConfig() Config {
	return Config{
		Lease:        defaultLease,
		Heartbeat:    defaultHeartbeat,
		BackoffBase:  defaultBackoffBase,
		BackoffMax:   defaultBackoffMax,
		MaxAttempts:  defaultMaxAttempts,
		PollInterval: defaultPollInterval,
	}
}

// Backoff returns the retry delay for attempt (1-indexed) using DefaultConfig's schedule:
// 30s * 2^(attempt-1) capped at 15m.
func Backoff(attempt int) time.Duration {
	return BackoffWithConfig(DefaultConfig(), attempt)
}

// BackoffWithConfig returns the retry delay for attempt (1-indexed) using cfg's base and cap.
func BackoffWithConfig(cfg Config, attempt int) time.Duration {
	base := cfg.BackoffBase
	if base <= 0 {
		base = defaultBackoffBase
	}
	maxD := cfg.BackoffMax
	if maxD <= 0 {
		maxD = defaultBackoffMax
	}
	if maxD < base {
		maxD = base
	}
	if attempt <= 1 {
		return base
	}
	d := base
	for i := 1; i < attempt; i++ {
		if d >= maxD/2 {
			return maxD
		}
		d *= 2
	}
	if d > maxD {
		return maxD
	}
	return d
}

// ErrLeaseLost is returned when Complete or ExtendLease finds that the job is no longer
// leased by the caller's owner ID.
var ErrLeaseLost = errors.New("jobs: lease lost")

// Enqueuer is the minimal port for enqueuing persistent background jobs.
type Enqueuer interface {
	Enqueue(ctx context.Context, job Job, runAt time.Time) (JobID, error)
}
