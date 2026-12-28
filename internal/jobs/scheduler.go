package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const sortableTimeLayout = "2006-01-02T15:04:05.000000000Z"

// Scheduler is a persistent SQLite lease-based job scheduler.
type Scheduler struct {
	db  *store.DB
	clk clock.Clock
	ids idgen.IDGen
	cfg Config

	mu       sync.RWMutex
	handlers map[Kind]Handler
}

var _ Enqueuer = (*Scheduler)(nil)

// New constructs a Scheduler backed by db, clk, ids, and cfg.
func New(db *store.DB, clk clock.Clock, ids idgen.IDGen, cfg Config) *Scheduler {
	if clk == nil {
		clk = clock.Real{}
	}
	if ids == nil {
		ids = idgen.NewULID(clk, nil)
	}
	def := DefaultConfig()
	if cfg.Lease <= 0 {
		cfg.Lease = def.Lease
	}
	if cfg.Heartbeat <= 0 {
		cfg.Heartbeat = cfg.Lease / 2
		if cfg.Heartbeat <= 0 {
			cfg.Heartbeat = def.Heartbeat
		}
	}
	if cfg.BackoffBase <= 0 {
		cfg.BackoffBase = def.BackoffBase
	}
	if cfg.BackoffMax <= 0 {
		cfg.BackoffMax = def.BackoffMax
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = def.MaxAttempts
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = def.PollInterval
	}
	if strings.TrimSpace(cfg.OwnerID) == "" {
		cfg.OwnerID = DefaultOwnerID(ids)
	}

	return &Scheduler{
		db:       db,
		clk:      clk,
		ids:      ids,
		cfg:      cfg,
		handlers: make(map[Kind]Handler),
	}
}

// OwnerID returns the lease owner identifier used by this scheduler instance.
func (s *Scheduler) OwnerID() string {
	if s == nil {
		return ""
	}
	return s.cfg.OwnerID
}

// Register binds a Handler to kind.
func (s *Scheduler) Register(kind Kind, h Handler) {
	if s == nil || kind == "" || h == nil {
		return
	}
	s.mu.Lock()
	s.handlers[kind] = h
	s.mu.Unlock()
}

func (s *Scheduler) handlerFor(kind Kind) (Handler, bool) {
	s.mu.RLock()
	h, ok := s.handlers[kind]
	s.mu.RUnlock()
	return h, ok
}

// Enqueue persists a pending job due at runAt. It rejects unregistered kinds with
// errs.CodeInvalidArgument (details.field = "kind") and deduplicates idempotently on DedupeKey.
func (s *Scheduler) Enqueue(ctx context.Context, job Job, runAt time.Time) (JobID, error) {
	if s == nil || s.db == nil || s.clk == nil || s.ids == nil {
		return "", errs.New(errs.CodeInternal, "job scheduler is not initialized")
	}
	if _, ok := s.handlerFor(job.Kind); !ok {
		return "", errs.InvalidArgument("kind", fmt.Sprintf("unregistered job kind %q", job.Kind))
	}

	maxAttempts := job.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = s.cfg.MaxAttempts
	}
	if runAt.IsZero() {
		runAt = s.clk.Now().UTC()
	}

	payloadStr := string(job.PayloadJSON)
	dedupeKey := strings.TrimSpace(job.DedupeKey)
	id := JobID(s.ids.New("job"))
	runAtStr := formatTime(runAt)

	if dedupeKey != "" {
		var resolvedID JobID
		err := retryBusy(ctx, func() error {
			tx, err := s.db.SQL().BeginTx(ctx, nil)
			if err != nil {
				return fmt.Errorf("jobs: begin enqueue tx: %w", err)
			}
			committed := false
			defer func() {
				if !committed {
					_ = tx.Rollback()
				}
			}()

			_, err = tx.ExecContext(ctx, `
INSERT INTO jobs (id, kind, payload_json, run_at, lease_owner, lease_until, attempts, max_attempts, last_error, state, dedupe_key)
VALUES (?, ?, ?, ?, '', '', 0, ?, '', ?, ?)
ON CONFLICT(dedupe_key) WHERE dedupe_key != '' DO NOTHING`,
				string(id), string(job.Kind), payloadStr, runAtStr, maxAttempts, string(StatePending), dedupeKey,
			)
			if err != nil {
				return fmt.Errorf("jobs: insert job %s: %w", id, err)
			}

			var existingID string
			if err := tx.QueryRowContext(ctx, `SELECT id FROM jobs WHERE dedupe_key = ?`, dedupeKey).Scan(&existingID); err != nil {
				return fmt.Errorf("jobs: lookup dedupe_key %q: %w", dedupeKey, err)
			}
			if err := tx.Commit(); err != nil {
				return fmt.Errorf("jobs: commit enqueue tx: %w", err)
			}
			committed = true
			resolvedID = JobID(existingID)
			return nil
		})
		if err != nil {
			return "", err
		}
		return resolvedID, nil
	}

	err := retryBusy(ctx, func() error {
		_, execErr := s.db.SQL().ExecContext(ctx, `
INSERT INTO jobs (id, kind, payload_json, run_at, lease_owner, lease_until, attempts, max_attempts, last_error, state, dedupe_key)
VALUES (?, ?, ?, ?, '', '', 0, ?, '', ?, '')`,
			string(id), string(job.Kind), payloadStr, runAtStr, maxAttempts, string(StatePending),
		)
		if execErr != nil {
			return fmt.Errorf("jobs: insert job %s: %w", id, execErr)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return id, nil
}

// Cancel transitions a pending job to cancelled. If the job is already running, done, or failed,
// Cancel returns errs.CodeConflict. Cancelling an already-cancelled job is idempotent.
func (s *Scheduler) Cancel(ctx context.Context, id JobID) error {
	if s == nil || s.db == nil {
		return errs.New(errs.CodeInternal, "job scheduler is not initialized")
	}
	if id == "" {
		return errs.InvalidArgument("job_id", "job id is required")
	}

	res, err := s.db.SQL().ExecContext(ctx,
		`UPDATE jobs SET state = ? WHERE id = ? AND state = ?`,
		string(StateCancelled), string(id), string(StatePending),
	)
	if err != nil {
		return fmt.Errorf("jobs: cancel job %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("jobs: cancel rows affected %s: %w", id, err)
	}
	if n == 1 {
		return nil
	}

	var curState string
	err = s.db.SQL().QueryRowContext(ctx, `SELECT state FROM jobs WHERE id = ?`, string(id)).Scan(&curState)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return errs.New(errs.CodeNotFound, fmt.Sprintf("job %q not found", id))
		}
		return fmt.Errorf("jobs: check state for cancel %s: %w", id, err)
	}
	if State(curState) == StateCancelled {
		return nil
	}
	return errs.New(
		errs.CodeConflict,
		fmt.Sprintf("job %s is in state %s and cannot be cancelled", id, curState),
		errs.WithDetails{"state": curState},
	)
}

// Get loads one job record by ID.
func (s *Scheduler) Get(ctx context.Context, id JobID) (Record, error) {
	if s == nil || s.db == nil {
		return Record{}, errs.New(errs.CodeInternal, "job scheduler is not initialized")
	}
	row := s.db.SQL().QueryRowContext(ctx, `
SELECT id, kind, payload_json, run_at, lease_owner, lease_until, attempts, max_attempts, last_error, state, dedupe_key
FROM jobs
WHERE id = ?`, string(id))
	rec, err := scanRecord(row.Scan)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Record{}, errs.New(errs.CodeNotFound, fmt.Sprintf("job %q not found", id))
		}
		return Record{}, fmt.Errorf("jobs: get job %s: %w", id, err)
	}
	return rec, nil
}

// FindByPayloadSubstr returns jobs matching kind (optional if empty) whose payload_json contains substr.
func (s *Scheduler) FindByPayloadSubstr(ctx context.Context, kind Kind, substr string) ([]Record, error) {
	if s == nil || s.db == nil {
		return nil, errs.New(errs.CodeInternal, "job scheduler is not initialized")
	}
	var (
		rows *sql.Rows
		err  error
	)
	pattern := "%" + substr + "%"
	if kind != "" {
		rows, err = s.db.SQL().QueryContext(ctx, `
SELECT id, kind, payload_json, run_at, lease_owner, lease_until, attempts, max_attempts, last_error, state, dedupe_key
FROM jobs
WHERE kind = ? AND payload_json LIKE ?
ORDER BY run_at ASC, id ASC`, string(kind), pattern)
	} else {
		rows, err = s.db.SQL().QueryContext(ctx, `
SELECT id, kind, payload_json, run_at, lease_owner, lease_until, attempts, max_attempts, last_error, state, dedupe_key
FROM jobs
WHERE payload_json LIKE ?
ORDER BY run_at ASC, id ASC`, pattern)
	}
	if err != nil {
		return nil, fmt.Errorf("jobs: find by payload: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []Record
	for rows.Next() {
		rec, scanErr := scanRecord(rows.Scan)
		if scanErr != nil {
			return nil, fmt.Errorf("jobs: scan job: %w", scanErr)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("jobs: iterate jobs: %w", err)
	}
	return out, nil
}

// Claim atomically claims up to limit due pending jobs (run_at <= now) or expired running jobs
// (lease_until <= now) for owner. On Postgres it executes a single atomic UPDATE ... FOR UPDATE
// SKIP LOCKED RETURNING statement; on SQLite it executes an immediate write transaction with
// bounded retry on SQLITE_BUSY.
func (s *Scheduler) Claim(ctx context.Context, owner string, limit int) ([]Record, error) {
	if s == nil || s.db == nil || s.clk == nil {
		return nil, errs.New(errs.CodeInternal, "job scheduler is not initialized")
	}
	if strings.TrimSpace(owner) == "" {
		owner = s.cfg.OwnerID
	}
	if limit <= 0 {
		limit = 1
	}

	now := s.clk.Now().UTC()
	nowStr := formatTime(now)
	leaseUntilStr := formatTime(now.Add(s.cfg.Lease))

	if s.db.Dialect() == "postgres" {
		var claimed []Record
		err := retryBusy(ctx, func() error {
			claimed = nil
			rows, err := s.db.SQL().QueryContext(ctx, `
UPDATE jobs
SET state       = ?,
    lease_owner = ?,
    lease_until = ?,
    attempts    = attempts + 1
WHERE id IN (
    SELECT id
    FROM jobs
    WHERE (state = ? AND run_at <= ?)
       OR (state = ? AND lease_until != '' AND lease_until <= ?)
    ORDER BY run_at ASC, id ASC
    LIMIT ?
    FOR UPDATE SKIP LOCKED
)
RETURNING id, kind, payload_json, run_at, lease_owner, lease_until, attempts, max_attempts, last_error, state, dedupe_key`,
				string(StateRunning), owner, leaseUntilStr,
				string(StatePending), nowStr,
				string(StateRunning), nowStr,
				limit,
			)
			if err != nil {
				return fmt.Errorf("jobs: claim postgres: %w", err)
			}
			defer func() { _ = rows.Close() }()

			for rows.Next() {
				rec, scanErr := scanRecord(rows.Scan)
				if scanErr != nil {
					return fmt.Errorf("jobs: scan claimed job: %w", scanErr)
				}
				claimed = append(claimed, rec)
			}
			if err := rows.Err(); err != nil {
				return fmt.Errorf("jobs: iterate claimed jobs: %w", err)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		return claimed, nil
	}

	var claimed []Record
	err := retryBusy(ctx, func() error {
		claimed = nil
		tx, err := s.db.SQL().BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("jobs: begin lease tx: %w", err)
		}
		committed := false
		defer func() {
			if !committed {
				_ = tx.Rollback()
			}
		}()

		rows, err := tx.QueryContext(ctx, `
SELECT id
FROM jobs
WHERE (state = ? AND run_at <= ?)
   OR (state = ? AND lease_until != '' AND lease_until <= ?)
ORDER BY run_at ASC, id ASC
LIMIT ?`,
			string(StatePending), nowStr,
			string(StateRunning), nowStr,
			limit,
		)
		if err != nil {
			return fmt.Errorf("jobs: select due jobs: %w", err)
		}
		var candidateIDs []string
		for rows.Next() {
			var cid string
			if scanErr := rows.Scan(&cid); scanErr != nil {
				_ = rows.Close()
				return fmt.Errorf("jobs: scan due job id: %w", scanErr)
			}
			candidateIDs = append(candidateIDs, cid)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return fmt.Errorf("jobs: iterate due job ids: %w", err)
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("jobs: close due job ids: %w", err)
		}
		if len(candidateIDs) == 0 {
			return nil
		}

		for _, candidateID := range candidateIDs {
			res, err := tx.ExecContext(ctx, `
UPDATE jobs
SET state       = ?,
    lease_owner = ?,
    lease_until = ?,
    attempts    = attempts + 1
WHERE id = ?
  AND ((state = ? AND run_at <= ?)
       OR (state = ? AND lease_until != '' AND lease_until <= ?))`,
				string(StateRunning), owner, leaseUntilStr,
				candidateID,
				string(StatePending), nowStr,
				string(StateRunning), nowStr,
			)
			if err != nil {
				return fmt.Errorf("jobs: lease update %s: %w", candidateID, err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return fmt.Errorf("jobs: lease rows affected %s: %w", candidateID, err)
			}
			if n == 0 {
				continue
			}

			row := tx.QueryRowContext(ctx, `
SELECT id, kind, payload_json, run_at, lease_owner, lease_until, attempts, max_attempts, last_error, state, dedupe_key
FROM jobs
WHERE id = ?`, candidateID)
			rec, err := scanRecord(row.Scan)
			if err != nil {
				return fmt.Errorf("jobs: reload leased job %s: %w", candidateID, err)
			}
			claimed = append(claimed, rec)
		}

		if err := tx.Commit(); err != nil {
			return fmt.Errorf("jobs: commit lease tx: %w", err)
		}
		committed = true
		return nil
	})
	if err != nil {
		return nil, err
	}
	return claimed, nil
}

// LeaseDue atomically claims one due pending job (run_at <= now) or expired running job
// (lease_until <= now) for owner.
func (s *Scheduler) LeaseDue(ctx context.Context, owner string) (Record, bool, error) {
	recs, err := s.Claim(ctx, owner, 1)
	if err != nil {
		return Record{}, false, err
	}
	if len(recs) == 0 {
		return Record{}, false, nil
	}
	return recs[0], true, nil
}

// ExtendLease renews lease_until for id if it is still running and owned by owner;
// otherwise returns ErrLeaseLost.
func (s *Scheduler) ExtendLease(ctx context.Context, id JobID, owner string, until time.Time) error {
	if s == nil || s.db == nil {
		return errs.New(errs.CodeInternal, "job scheduler is not initialized")
	}
	err := retryBusy(ctx, func() error {
		res, err := s.db.SQL().ExecContext(ctx, `
UPDATE jobs
SET lease_until = ?
WHERE id = ? AND state = ? AND lease_owner = ?`,
			formatTime(until), string(id), string(StateRunning), owner,
		)
		if err != nil {
			return fmt.Errorf("jobs: extend lease %s: %w", id, err)
		}
		return checkLeaseAffected(res)
	})
	if errors.Is(err, ErrLeaseLost) {
		s.logLeaseLost(ctx, id, owner)
	}
	return err
}

// Complete finalizes a leased job according to res if it is still owned by owner;
// otherwise returns ErrLeaseLost without modifying the row.
func (s *Scheduler) Complete(ctx context.Context, id JobID, owner string, res Result) error {
	if s == nil || s.db == nil || s.clk == nil {
		return errs.New(errs.CodeInternal, "job scheduler is not initialized")
	}

	err := retryBusy(ctx, func() error {
		switch res.Outcome {
		case OutcomeDone:
			r, err := s.db.SQL().ExecContext(ctx, `
UPDATE jobs
SET state = ?, lease_owner = '', lease_until = '', last_error = ''
WHERE id = ? AND state = ? AND lease_owner = ?`,
				string(StateDone), string(id), string(StateRunning), owner,
			)
			if err != nil {
				return fmt.Errorf("jobs: complete done %s: %w", id, err)
			}
			return checkLeaseAffected(r)

		case OutcomeFail:
			lastErr := redactErrorText(res.Err)
			r, err := s.db.SQL().ExecContext(ctx, `
UPDATE jobs
SET state = ?, lease_owner = '', lease_until = '', last_error = ?
WHERE id = ? AND state = ? AND lease_owner = ?`,
				string(StateFailed), lastErr, string(id), string(StateRunning), owner,
			)
			if err != nil {
				return fmt.Errorf("jobs: complete fail %s: %w", id, err)
			}
			return checkLeaseAffected(r)

		case OutcomeReschedule:
			runAt := res.RunAt.UTC()
			if runAt.IsZero() {
				runAt = s.clk.Now().UTC()
			}
			lastErr := redactErrorText(res.Err)
			r, err := s.db.SQL().ExecContext(ctx, `
UPDATE jobs
SET state       = ?,
    run_at      = ?,
    lease_owner = '',
    lease_until = '',
    attempts    = CASE WHEN attempts > 0 THEN attempts - 1 ELSE 0 END,
    last_error  = ?
WHERE id = ? AND state = ? AND lease_owner = ?`,
				string(StatePending), formatTime(runAt), lastErr, string(id), string(StateRunning), owner,
			)
			if err != nil {
				return fmt.Errorf("jobs: complete reschedule %s: %w", id, err)
			}
			return checkLeaseAffected(r)

		case OutcomeRetry:
			tx, err := s.db.SQL().BeginTx(ctx, nil)
			if err != nil {
				return fmt.Errorf("jobs: begin retry tx %s: %w", id, err)
			}
			committed := false
			defer func() {
				if !committed {
					_ = tx.Rollback()
				}
			}()

			var (
				curState    string
				curOwner    string
				attempts    int
				maxAttempts int
			)
			err = tx.QueryRowContext(ctx,
				`SELECT state, lease_owner, attempts, max_attempts FROM jobs WHERE id = ?`,
				string(id),
			).Scan(&curState, &curOwner, &attempts, &maxAttempts)
			if err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return ErrLeaseLost
				}
				return fmt.Errorf("jobs: load retry job %s: %w", id, err)
			}
			if State(curState) != StateRunning || curOwner != owner {
				return ErrLeaseLost
			}
			if maxAttempts <= 0 {
				maxAttempts = s.cfg.MaxAttempts
			}
			lastErr := redactErrorText(res.Err)
			if attempts >= maxAttempts {
				r, err := tx.ExecContext(ctx, `
UPDATE jobs
SET state = ?, lease_owner = '', lease_until = '', last_error = ?
WHERE id = ? AND state = ? AND lease_owner = ?`,
					string(StateFailed), lastErr, string(id), string(StateRunning), owner,
				)
				if err != nil {
					return fmt.Errorf("jobs: fail exhausted retry %s: %w", id, err)
				}
				if err := checkLeaseAffected(r); err != nil {
					return err
				}
			} else {
				nextRunAt := s.clk.Now().UTC().Add(BackoffWithConfig(s.cfg, attempts))
				r, err := tx.ExecContext(ctx, `
UPDATE jobs
SET state = ?, run_at = ?, lease_owner = '', lease_until = '', last_error = ?
WHERE id = ? AND state = ? AND lease_owner = ?`,
					string(StatePending), formatTime(nextRunAt), lastErr, string(id), string(StateRunning), owner,
				)
				if err != nil {
					return fmt.Errorf("jobs: schedule retry %s: %w", id, err)
				}
				if err := checkLeaseAffected(r); err != nil {
					return err
				}
			}
			if err := tx.Commit(); err != nil {
				return fmt.Errorf("jobs: commit retry tx %s: %w", id, err)
			}
			committed = true
			return nil

		default:
			return errs.New(errs.CodeInternal, fmt.Sprintf("unknown job outcome %d", res.Outcome))
		}
	})
	if errors.Is(err, ErrLeaseLost) {
		s.logLeaseLost(ctx, id, owner)
	}
	return err
}

func (s *Scheduler) logLeaseLost(ctx context.Context, id JobID, owner string) {
	if s != nil && s.cfg.Logger != nil {
		s.cfg.Logger.WarnContext(ctx, "jobs.lease_lost", "job_id", string(id), "owner", owner)
	}
}

func retryBusy(ctx context.Context, fn func() error) error {
	const maxAttempts = 32
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		err := fn()
		if err == nil || !store.IsRetryable(err) {
			return err
		}
		lastErr = err
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if attempt < 4 {
			runtime.Gosched()
			continue
		}
		timer := time.NewTimer(time.Duration(attempt-2) * 2 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return lastErr
}

// RunOnce claims and executes all currently due jobs sequentially and returns the count executed.
func (s *Scheduler) RunOnce(ctx context.Context) (int, error) {
	if s == nil || s.db == nil || s.clk == nil {
		return 0, errs.New(errs.CodeInternal, "job scheduler is not initialized")
	}

	executed := 0
	for {
		if ctx.Err() != nil {
			return executed, ctx.Err()
		}
		rec, ok, err := s.LeaseDue(ctx, s.cfg.OwnerID)
		if err != nil {
			return executed, err
		}
		if !ok {
			return executed, nil
		}

		if err := s.executeLeased(ctx, rec); err != nil {
			if ctx.Err() != nil {
				return executed, ctx.Err()
			}
			return executed, err
		}
		executed++
	}
}

// Run polls for due jobs until ctx is cancelled.
func (s *Scheduler) Run(ctx context.Context) error {
	if s == nil || s.db == nil || s.clk == nil {
		return errs.New(errs.CodeInternal, "job scheduler is not initialized")
	}

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, err := s.RunOnce(ctx); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		if err := s.clk.Sleep(ctx, s.cfg.PollInterval); err != nil {
			return err
		}
	}
}

func (s *Scheduler) executeLeased(ctx context.Context, rec Record) error {
	handler, ok := s.handlerFor(rec.Kind)
	if !ok {
		err := s.Complete(ctx, rec.ID, s.cfg.OwnerID, Fail(errs.InvalidArgument("kind", fmt.Sprintf("no handler registered for kind %q", rec.Kind))))
		if errors.Is(err, ErrLeaseLost) {
			return nil
		}
		return err
	}

	handlerCtx, cancelHandler := context.WithCancel(ctx)
	defer cancelHandler()

	hbCtx, cancelHB := context.WithCancel(ctx)
	hbDone := make(chan struct{})
	go func() {
		defer close(hbDone)
		interval := s.cfg.Heartbeat
		// Renew slightly ahead of the exact half-lease boundary to absorb DB/network RTT.
		margin := min(500*time.Millisecond, interval/10)
		firstInterval := interval - margin
		if firstInterval <= 0 {
			firstInterval = interval
		}
		nextBeat := s.clk.Now().UTC().Add(firstInterval)
		for {
			wait := nextBeat.Sub(s.clk.Now().UTC())
			if wait < 0 {
				wait = 0
			}
			timer := s.clk.NewTimer(wait)
			select {
			case <-hbCtx.Done():
				timer.Stop()
				return
			case <-timer.C():
				now := s.clk.Now().UTC()
				until := now.Add(s.cfg.Lease)
				if err := s.ExtendLease(hbCtx, rec.ID, s.cfg.OwnerID, until); err != nil {
					if errors.Is(err, ErrLeaseLost) {
						cancelHandler()
					}
					return
				}
				nextBeat = nextBeat.Add(interval)
				if nextBeat.Before(now) {
					nextBeat = now.Add(interval)
				}
			}
		}
	}()

	res := handler(handlerCtx, rec)
	cancelHB()
	<-hbDone

	// If the scheduler context itself was cancelled (process stop / worker killed mid-run),
	// leave the job leased so another worker reclaims it after lease_until expires (AC4).
	if ctx.Err() != nil {
		return ctx.Err()
	}

	if err := s.Complete(ctx, rec.ID, s.cfg.OwnerID, res); err != nil {
		if errors.Is(err, ErrLeaseLost) {
			return nil
		}
		return err
	}
	return nil
}

func checkLeaseAffected(r sql.Result) error {
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrLeaseLost
	}
	return nil
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(sortableTimeLayout)
}

func parseTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339Nano, s)
}

func scanRecord(scan func(dest ...any) error) (Record, error) {
	var (
		id          string
		kind        string
		payloadStr  string
		runAtStr    string
		leaseOwner  string
		leaseUntilS string
		attempts    int
		maxAttempts int
		lastError   string
		state       string
		dedupeKey   string
	)
	if err := scan(
		&id, &kind, &payloadStr, &runAtStr, &leaseOwner, &leaseUntilS,
		&attempts, &maxAttempts, &lastError, &state, &dedupeKey,
	); err != nil {
		return Record{}, err
	}
	runAt, err := parseTime(runAtStr)
	if err != nil {
		return Record{}, fmt.Errorf("parse run_at: %w", err)
	}
	leaseUntil, err := parseTime(leaseUntilS)
	if err != nil {
		return Record{}, fmt.Errorf("parse lease_until: %w", err)
	}
	var payload json.RawMessage
	if payloadStr != "" {
		payload = json.RawMessage(payloadStr)
	}
	return Record{
		ID:          JobID(id),
		Kind:        Kind(kind),
		PayloadJSON: payload,
		RunAt:       runAt.UTC(),
		State:       State(state),
		Attempts:    attempts,
		MaxAttempts: maxAttempts,
		LeaseOwner:  leaseOwner,
		LeaseUntil:  leaseUntil.UTC(),
		LastError:   lastError,
		DedupeKey:   dedupeKey,
	}, nil
}

var kvSecretRe = regexp.MustCompile(`(?i)\b(access_token|refresh_token|client_secret|app_secret|secret|token|password|authorization)=([^\s&#"'<>]+)`)

func redactErrorText(err error) string {
	if err == nil {
		return ""
	}
	raw := err.Error()
	// Marshal as a JSON string and run obs.RedactJSON so both DefaultRegistry secrets
	// and URL query secrets (access_token, client_secret, code) are scrubbed.
	scrubbed := raw
	if b, mErr := json.Marshal(raw); mErr == nil {
		var out string
		if uErr := json.Unmarshal(obs.RedactJSON(b), &out); uErr == nil {
			scrubbed = out
		}
	} else {
		scrubbed = obs.DefaultRegistry().RedactString(raw)
	}
	return kvSecretRe.ReplaceAllString(scrubbed, "${1}="+obs.RedactedValue)
}
