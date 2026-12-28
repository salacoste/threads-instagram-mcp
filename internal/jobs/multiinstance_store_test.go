package jobs_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-18-03-2
// FR-121 AC1
func TestTwoSchedulers_EachJobExactlyOnce(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	ids := testkit.SeqIDGen()

	cfgA := jobs.DefaultConfig()
	cfgA.OwnerID = "inst-a"
	schedA := jobs.New(db.DB, clk, ids, cfgA)

	cfgB := jobs.DefaultConfig()
	cfgB.OwnerID = "inst-b"
	schedB := jobs.New(db.DB, clk, ids, cfgB)

	var (
		mu       sync.Mutex
		counts   = make(map[jobs.JobID]int, 200)
		byOwner  = make(map[string]int, 2)
	)
	makeHandler := func(owner string) jobs.Handler {
		return func(_ context.Context, rec jobs.Record) jobs.Result {
			mu.Lock()
			counts[rec.ID]++
			byOwner[owner]++
			mu.Unlock()
			return jobs.Done()
		}
	}
	schedA.Register(kindTestNoop, makeHandler("inst-a"))
	schedB.Register(kindTestNoop, makeHandler("inst-b"))

	const totalJobs = 200
	enqueued := make([]jobs.JobID, 0, totalJobs)
	for i := 0; i < totalJobs; i++ {
		id, err := schedA.Enqueue(ctx, jobs.Job{
			Kind:        kindTestNoop,
			PayloadJSON: json.RawMessage(fmt.Sprintf(`{"idx":%d}`, i)),
		}, testkit.T0)
		if err != nil {
			t.Fatalf("Enqueue(%d): %v", i, err)
		}
		enqueued = append(enqueued, id)
	}

	start := make(chan struct{})
	errCh := make(chan error, 2)
	var wg sync.WaitGroup
	for _, s := range []*jobs.Scheduler{schedA, schedB} {
		wg.Add(1)
		go func(sched *jobs.Scheduler) {
			defer wg.Done()
			<-start
			for {
				n, err := sched.RunOnce(ctx)
				if err != nil {
					errCh <- fmt.Errorf("%s RunOnce: %w", sched.OwnerID(), err)
					return
				}
				if n == 0 {
					return
				}
			}
		}(s)
	}
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(counts) != totalJobs {
		t.Fatalf("executed distinct jobs = %d, want %d (byOwner=%v)", len(counts), totalJobs, byOwner)
	}
	for _, id := range enqueued {
		if got := counts[id]; got != 1 {
			t.Errorf("job %s executed %d times, want 1", id, got)
		}
		rec, err := schedA.Get(ctx, id)
		if err != nil {
			t.Fatalf("Get(%s): %v", id, err)
		}
		if rec.State != jobs.StateDone {
			t.Errorf("job %s state = %s, want done", id, rec.State)
		}
	}
}

// T-18-03-3
// FR-121 AC1
func TestTwoSchedulers_LeaseExpiryTakeoverRejectsStaleOwner(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	ids := testkit.SeqIDGen()

	cfgA := jobs.DefaultConfig()
	cfgA.OwnerID = "inst-a"
	schedA := jobs.New(db.DB, clk, ids, cfgA)
	schedA.Register(kindTestNoop, noopHandler)

	cfgB := jobs.DefaultConfig()
	cfgB.OwnerID = "inst-b"
	schedB := jobs.New(db.DB, clk, ids, cfgB)

	var (
		mu      sync.Mutex
		runners []string
	)
	schedB.Register(kindTestNoop, func(_ context.Context, rec jobs.Record) jobs.Result {
		mu.Lock()
		runners = append(runners, rec.LeaseOwner)
		mu.Unlock()
		return jobs.Done()
	})

	jobID, err := schedA.Enqueue(ctx, jobs.Job{
		Kind:        kindTestNoop,
		PayloadJSON: json.RawMessage(`{"job":"takeover"}`),
	}, testkit.T0)
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	// Instance A claims J (2m lease) and stops without completing.
	recA, ok, err := schedA.LeaseDue(ctx, "inst-a")
	if err != nil || !ok {
		t.Fatalf("LeaseDue(inst-a) = (%+v, %v, %v)", recA, ok, err)
	}
	if recA.ID != jobID || recA.LeaseOwner != "inst-a" {
		t.Fatalf("unexpected initial lease: %+v", recA)
	}

	// Advance clock past the 2m lease (2m1s); Instance B takes over and completes J once.
	clk.Advance(2*time.Minute + time.Second)
	ran, err := schedB.RunOnce(ctx)
	if err != nil {
		t.Fatalf("schedB.RunOnce: %v", err)
	}
	if ran != 1 {
		t.Fatalf("schedB.RunOnce ran = %d, want 1", ran)
	}

	mu.Lock()
	gotRunners := append([]string(nil), runners...)
	mu.Unlock()
	if len(gotRunners) != 1 || gotRunners[0] != "inst-b" {
		t.Fatalf("runners = %v, want [inst-b]", gotRunners)
	}

	// Stale owner A later attempts to complete J with Fail -> ErrLeaseLost; B's done result stands.
	err = schedA.Complete(ctx, jobID, "inst-a", jobs.Fail(errors.New("stale owner fail")))
	if !errors.Is(err, jobs.ErrLeaseLost) {
		t.Fatalf("stale Complete(inst-a) = %v, want jobs.ErrLeaseLost", err)
	}

	finalRec, err := schedB.Get(ctx, jobID)
	if err != nil {
		t.Fatalf("Get final: %v", err)
	}
	if finalRec.State != jobs.StateDone {
		t.Fatalf("final state = %s, want done (B's result)", finalRec.State)
	}
	if finalRec.LastError != "" {
		t.Fatalf("final last_error = %q, want empty (stale owner must not overwrite)", finalRec.LastError)
	}
	if finalRec.Attempts != 2 {
		t.Fatalf("final attempts = %d, want 2", finalRec.Attempts)
	}
}
