package jobs_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

const kindTestNoop jobs.Kind = "test_noop"

// T-18-03-1
// FR-121 AC1
func TestJobsLease_ClaimIsAtomicUnderConcurrency(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	ids := testkit.SeqIDGen()

	sched := jobs.New(db.DB, clk, ids, jobs.DefaultConfig())
	sched.Register(kindTestNoop, noopHandler)

	const (
		totalJobs = 10
		racers    = 50
	)
	expectedIDs := make(map[jobs.JobID]bool, totalJobs)
	for i := 0; i < totalJobs; i++ {
		id, err := sched.Enqueue(ctx, jobs.Job{
			Kind:        kindTestNoop,
			PayloadJSON: json.RawMessage(fmt.Sprintf(`{"n":%d}`, i)),
		}, testkit.T0)
		if err != nil {
			t.Fatalf("Enqueue(%d): %v", i, err)
		}
		expectedIDs[id] = true
	}

	type claimOutcome struct {
		owner string
		rec   jobs.Record
		ok    bool
		err   error
	}

	results := make([]claimOutcome, racers)
	start := make(chan struct{})
	var readyWg sync.WaitGroup
	var doneWg sync.WaitGroup

	for i := 0; i < racers; i++ {
		owner := fmt.Sprintf("racer-%02d", i)
		readyWg.Add(1)
		doneWg.Add(1)
		go func(idx int, own string) {
			defer doneWg.Done()
			readyWg.Done()
			<-start
			rec, ok, err := sched.LeaseDue(ctx, own)
			results[idx] = claimOutcome{owner: own, rec: rec, ok: ok, err: err}
		}(i, owner)
	}

	readyWg.Wait()
	close(start)
	doneWg.Wait()

	ownersByJob := make(map[jobs.JobID]string, totalJobs)
	for _, r := range results {
		if r.err != nil {
			t.Errorf("owner %s LeaseDue error: %v", r.owner, r.err)
			continue
		}
		if !r.ok {
			continue
		}
		if !expectedIDs[r.rec.ID] {
			t.Errorf("owner %s claimed unknown job %s", r.owner, r.rec.ID)
		}
		if prev, dup := ownersByJob[r.rec.ID]; dup {
			t.Errorf("job %s claimed by two owners: %s and %s", r.rec.ID, prev, r.owner)
		}
		if r.rec.LeaseOwner != r.owner {
			t.Errorf("job %s LeaseOwner = %q, want %q", r.rec.ID, r.rec.LeaseOwner, r.owner)
		}
		ownersByJob[r.rec.ID] = r.owner
	}

	if len(ownersByJob) != totalJobs {
		t.Fatalf("total claimed jobs = %d, want %d", len(ownersByJob), totalJobs)
	}

	for id, wantOwner := range ownersByJob {
		rec, err := sched.Get(ctx, id)
		if err != nil {
			t.Fatalf("Get(%s): %v", id, err)
		}
		if rec.State != jobs.StateRunning || rec.LeaseOwner != wantOwner || rec.Attempts != 1 {
			t.Errorf("job %s state=%s owner=%q attempts=%d, want running/%q/1",
				id, rec.State, rec.LeaseOwner, rec.Attempts, wantOwner)
		}
	}
}
