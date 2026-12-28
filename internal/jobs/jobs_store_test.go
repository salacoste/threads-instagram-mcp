package jobs_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func noopHandler(_ context.Context, _ jobs.Record) jobs.Result { return jobs.Done() }

// T-14-01-1
// FR-094 AC2
func TestJobs_LeaseIsExclusive(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	ids := testkit.SeqIDGen()

	cfgA := jobs.DefaultConfig()
	cfgA.OwnerID = "worker_a"
	schedA := jobs.New(db.DB, clk, ids, cfgA)
	schedA.Register(jobs.KindPublishScheduled, noopHandler)

	cfgB := jobs.DefaultConfig()
	cfgB.OwnerID = "worker_b"
	schedB := jobs.New(db.DB, clk, ids, cfgB)
	schedB.Register(jobs.KindPublishScheduled, noopHandler)

	jobID, err := schedA.Enqueue(ctx, jobs.Job{
		Kind:        jobs.KindPublishScheduled,
		PayloadJSON: json.RawMessage(`{"op_id":"op_1"}`),
	}, testkit.T0)
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	const racers = 50
	var leased atomic.Int64
	var startWg sync.WaitGroup
	startCh := make(chan struct{})
	var doneWg sync.WaitGroup

	for i := 0; i < racers; i++ {
		sched := schedA
		owner := "worker_a"
		if i%2 == 1 {
			sched = schedB
			owner = "worker_b"
		}
		startWg.Add(1)
		doneWg.Add(1)
		go func(s *jobs.Scheduler, own string) {
			defer doneWg.Done()
			startWg.Done()
			<-startCh
			rec, ok, leaseErr := s.LeaseDue(ctx, own)
			if leaseErr != nil {
				t.Errorf("LeaseDue(%s): %v", own, leaseErr)
				return
			}
			if ok {
				if rec.ID != jobID {
					t.Errorf("leased ID = %s, want %s", rec.ID, jobID)
				}
				leased.Add(1)
			}
		}(sched, owner)
	}

	startWg.Wait()
	close(startCh)
	doneWg.Wait()

	if got := leased.Load(); got != 1 {
		t.Fatalf("total successful leases = %d, want 1", got)
	}

	rec, err := schedA.Get(ctx, jobID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if rec.State != jobs.StateRunning {
		t.Errorf("state = %s, want running", rec.State)
	}
	if rec.Attempts != 1 {
		t.Errorf("attempts = %d, want 1", rec.Attempts)
	}
}

// T-14-01-2
// FR-094 AC2
func TestJobs_ExpiredLeaseIsReclaimable(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	ids := testkit.SeqIDGen()

	cfgA := jobs.DefaultConfig()
	cfgA.OwnerID = "worker_a"
	schedA := jobs.New(db.DB, clk, ids, cfgA)
	schedA.Register(jobs.KindPublishScheduled, noopHandler)

	cfgB := jobs.DefaultConfig()
	cfgB.OwnerID = "worker_b"
	schedB := jobs.New(db.DB, clk, ids, cfgB)
	schedB.Register(jobs.KindPublishScheduled, noopHandler)

	jobID, err := schedA.Enqueue(ctx, jobs.Job{
		Kind:        jobs.KindPublishScheduled,
		PayloadJSON: json.RawMessage(`{"op_id":"op_exp"}`),
	}, testkit.T0)
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	recA, ok, err := schedA.LeaseDue(ctx, "worker_a")
	if err != nil || !ok {
		t.Fatalf("LeaseDue(worker_a) = (%+v, %v, %v)", recA, ok, err)
	}
	if recA.Attempts != 1 || recA.LeaseOwner != "worker_a" {
		t.Fatalf("unexpected initial lease: %+v", recA)
	}

	// Before lease expires: worker_b cannot lease.
	clk.Advance(time.Minute)
	if _, ok, err := schedB.LeaseDue(ctx, "worker_b"); err != nil || ok {
		t.Fatalf("LeaseDue before expiry = (%v, %v), want (false, nil)", ok, err)
	}

	// Past lease_until (T0+2m+1s): worker_b reclaims it.
	clk.Advance(time.Minute + time.Second)
	recB, ok, err := schedB.LeaseDue(ctx, "worker_b")
	if err != nil || !ok {
		t.Fatalf("LeaseDue after expiry = (%+v, %v, %v)", recB, ok, err)
	}
	if recB.ID != jobID || recB.LeaseOwner != "worker_b" || recB.Attempts != 2 {
		t.Fatalf("unexpected reclaimed lease: %+v", recB)
	}
}

// T-14-01-3
// FR-094 AC2
func TestJobs_CompleteRequiresLeaseOwner(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	ids := testkit.SeqIDGen()

	cfg := jobs.DefaultConfig()
	sched := jobs.New(db.DB, clk, ids, cfg)
	sched.Register(jobs.KindPublishScheduled, noopHandler)

	jobID, err := sched.Enqueue(ctx, jobs.Job{
		Kind:        jobs.KindPublishScheduled,
		PayloadJSON: json.RawMessage(`{"op_id":"op_lost"}`),
	}, testkit.T0)
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	if _, ok, err := sched.LeaseDue(ctx, "worker_a"); err != nil || !ok {
		t.Fatalf("LeaseDue(worker_a): ok=%v err=%v", ok, err)
	}

	clk.Advance(2*time.Minute + time.Second)
	if _, ok, err := sched.LeaseDue(ctx, "worker_b"); err != nil || !ok {
		t.Fatalf("LeaseDue(worker_b): ok=%v err=%v", ok, err)
	}

	// Stale owner worker_a tries to Complete -> ErrLeaseLost, row still running by worker_b.
	err = sched.Complete(ctx, jobID, "worker_a", jobs.Done())
	if !errors.Is(err, jobs.ErrLeaseLost) {
		t.Fatalf("Complete(worker_a) = %v, want ErrLeaseLost", err)
	}

	rec, err := sched.Get(ctx, jobID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if rec.State != jobs.StateRunning || rec.LeaseOwner != "worker_b" {
		t.Fatalf("row mutated by stale owner: %+v", rec)
	}
}

// T-14-01-4
// FR-094 AC2
func TestJobs_DedupeKeyIsUnique(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	ids := testkit.SeqIDGen()

	sched := jobs.New(db.DB, clk, ids, jobs.DefaultConfig())
	sched.Register(jobs.KindPublishScheduled, noopHandler)

	id1, err := sched.Enqueue(ctx, jobs.Job{
		Kind:        jobs.KindPublishScheduled,
		PayloadJSON: json.RawMessage(`{"op_id":"op_dup"}`),
		DedupeKey:   "publish_scheduled:op_dup",
	}, testkit.T0)
	if err != nil {
		t.Fatalf("first Enqueue: %v", err)
	}

	id2, err := sched.Enqueue(ctx, jobs.Job{
		Kind:        jobs.KindPublishScheduled,
		PayloadJSON: json.RawMessage(`{"op_id":"op_dup"}`),
		DedupeKey:   "publish_scheduled:op_dup",
	}, testkit.T0.Add(time.Hour))
	if err != nil {
		t.Fatalf("second Enqueue: %v", err)
	}
	if id1 != id2 {
		t.Fatalf("deduped job IDs differ: %s vs %s", id1, id2)
	}

	var count int
	if err := db.SQL().QueryRow(`SELECT COUNT(*) FROM jobs`).Scan(&count); err != nil {
		t.Fatalf("count jobs: %v", err)
	}
	if count != 1 {
		t.Fatalf("jobs row count = %d, want 1", count)
	}
}

// T-14-01-12
// FR-094 AC2
func TestJobs_CancelQueuedAndLeased(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	ids := testkit.SeqIDGen()

	sched := jobs.New(db.DB, clk, ids, jobs.DefaultConfig())
	sched.Register(jobs.KindPublishScheduled, noopHandler)

	// Case 1: pending -> cancelled.
	idQueued, err := sched.Enqueue(ctx, jobs.Job{
		Kind:        jobs.KindPublishScheduled,
		PayloadJSON: json.RawMessage(`{"op_id":"op_q"}`),
	}, testkit.T0.Add(time.Hour))
	if err != nil {
		t.Fatalf("Enqueue queued: %v", err)
	}
	if err := sched.Cancel(ctx, idQueued); err != nil {
		t.Fatalf("Cancel(queued): %v", err)
	}
	rec, err := sched.Get(ctx, idQueued)
	if err != nil {
		t.Fatalf("Get(queued): %v", err)
	}
	if rec.State != jobs.StateCancelled {
		t.Fatalf("state = %s, want cancelled", rec.State)
	}

	// Case 2: leased (running) -> conflict.
	idLeased, err := sched.Enqueue(ctx, jobs.Job{
		Kind:        jobs.KindPublishScheduled,
		PayloadJSON: json.RawMessage(`{"op_id":"op_l"}`),
	}, testkit.T0)
	if err != nil {
		t.Fatalf("Enqueue leased: %v", err)
	}
	if _, ok, err := sched.LeaseDue(ctx, "worker_a"); err != nil || !ok {
		t.Fatalf("LeaseDue: ok=%v err=%v", ok, err)
	}
	err = sched.Cancel(ctx, idLeased)
	de, ok := errs.As(err)
	if !ok || de.Code != errs.CodeConflict {
		t.Fatalf("Cancel(leased) = %v, want errs.CodeConflict", err)
	}
}

// T-14-01-13
// FR-094 AC2
func TestJobs_EnqueueRejectsUnknownKind(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	ids := testkit.SeqIDGen()

	sched := jobs.New(db.DB, clk, ids, jobs.DefaultConfig())

	_, err := sched.Enqueue(ctx, jobs.Job{
		Kind:        jobs.Kind("nonexistent_kind"),
		PayloadJSON: json.RawMessage(`{}`),
	}, testkit.T0)
	de, ok := errs.As(err)
	if !ok || de.Code != errs.CodeInvalidArgument {
		t.Fatalf("Enqueue(unknown) = %v, want invalid_argument", err)
	}
	if de.Details["field"] != "kind" {
		t.Errorf("details.field = %v, want kind", de.Details["field"])
	}

	var count int
	if err := db.SQL().QueryRow(`SELECT COUNT(*) FROM jobs`).Scan(&count); err != nil {
		t.Fatalf("count jobs: %v", err)
	}
	if count != 0 {
		t.Fatalf("jobs row count = %d, want 0", count)
	}
}
