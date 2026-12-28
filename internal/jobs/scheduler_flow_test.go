package jobs_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-14-01-5
// FR-094 AC2, NFR-REL-2
func TestFlow_DueJobRunsAtRunAt_NoFault(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clk := clock.Real{}
		db := testkit.NewDB(t, store.WithClock(clk))
		ids := testkit.SeqIDGen()
		sched := jobs.New(db.DB, clk, ids, jobs.DefaultConfig())

		var mu sync.Mutex
		var ranAt []time.Time
		sched.Register(jobs.KindPublishScheduled, func(_ context.Context, _ jobs.Record) jobs.Result {
			mu.Lock()
			ranAt = append(ranAt, clk.Now().UTC())
			mu.Unlock()
			return jobs.Done()
		})

		start := clk.Now().UTC()
		runAt := start.Add(time.Hour)
		jobID, err := sched.Enqueue(context.Background(), jobs.Job{
			Kind:        jobs.KindPublishScheduled,
			PayloadJSON: json.RawMessage(`{"op_id":"op_due"}`),
		}, runAt)
		if err != nil {
			t.Fatalf("Enqueue: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = sched.Run(ctx)
		}()

		// Advance to 1s before runAt: handler must not have fired.
		_ = clk.Sleep(context.Background(), time.Hour-time.Second)
		synctest.Wait()
		mu.Lock()
		beforeCount := len(ranAt)
		mu.Unlock()
		if beforeCount != 0 {
			t.Fatalf("job ran %d times before run_at", beforeCount)
		}

		// Advance past runAt.
		_ = clk.Sleep(context.Background(), 2*time.Second)
		synctest.Wait()
		cancel()
		<-done

		mu.Lock()
		gotTimes := append([]time.Time(nil), ranAt...)
		mu.Unlock()
		if len(gotTimes) != 1 {
			t.Fatalf("job ran %d times, want 1", len(gotTimes))
		}
		if gotTimes[0].Before(runAt) || gotTimes[0].After(runAt.Add(2*time.Second)) {
			t.Errorf("ranAt = %v, want within [%v, %v]", gotTimes[0], runAt, runAt.Add(2*time.Second))
		}

		rec, err := sched.Get(context.Background(), jobID)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if rec.State != jobs.StateDone {
			t.Errorf("state = %s, want done", rec.State)
		}
	})
}

// T-14-01-6
// FR-094 AC2, NFR-REL-2
func TestFlow_RestartRunsQueuedJob_SchedulerStopped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clk := clock.Real{}
		db := testkit.NewDB(t, store.WithClock(clk))
		ids := testkit.SeqIDGen()

		sched1 := jobs.New(db.DB, clk, ids, jobs.DefaultConfig())
		var ran atomic.Int64
		sched1.Register(jobs.KindPublishScheduled, func(_ context.Context, _ jobs.Record) jobs.Result {
			ran.Add(1)
			return jobs.Done()
		})

		runAt := clk.Now().UTC().Add(30 * time.Minute)
		jobID, err := sched1.Enqueue(context.Background(), jobs.Job{
			Kind:        jobs.KindPublishScheduled,
			PayloadJSON: json.RawMessage(`{"op_id":"op_restart"}`),
		}, runAt)
		if err != nil {
			t.Fatalf("Enqueue: %v", err)
		}

		ctx1, cancel1 := context.WithCancel(context.Background())
		done1 := make(chan struct{})
		go func() {
			defer close(done1)
			_ = sched1.Run(ctx1)
		}()

		// Stop scheduler 1 at T0+10m (well before runAt).
		_ = clk.Sleep(context.Background(), 10*time.Minute)
		cancel1()
		<-done1

		if ran.Load() != 0 {
			t.Fatalf("job ran before restart")
		}

		// Start scheduler 2 on the same SQLite DB.
		sched2 := jobs.New(db.DB, clk, ids, jobs.DefaultConfig())
		sched2.Register(jobs.KindPublishScheduled, func(_ context.Context, _ jobs.Record) jobs.Result {
			ran.Add(1)
			return jobs.Done()
		})

		ctx2, cancel2 := context.WithCancel(context.Background())
		done2 := make(chan struct{})
		go func() {
			defer close(done2)
			_ = sched2.Run(ctx2)
		}()

		_ = clk.Sleep(context.Background(), 20*time.Minute+2*time.Second)
		synctest.Wait()
		cancel2()
		<-done2

		if ran.Load() != 1 {
			t.Fatalf("ran = %d, want 1", ran.Load())
		}
		rec, err := sched2.Get(context.Background(), jobID)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if rec.State != jobs.StateDone {
			t.Errorf("state = %s, want done", rec.State)
		}
	})
}

// T-14-01-7
// FR-094 AC2, NFR-REL-2
func TestFlow_HandlerKilled_LeaseExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clk := clock.Real{}
		db := testkit.NewDB(t, store.WithClock(clk))
		ids := testkit.SeqIDGen()

		cfgA := jobs.DefaultConfig()
		cfgA.OwnerID = "worker_a"
		schedA := jobs.New(db.DB, clk, ids, cfgA)

		started := make(chan struct{})
		schedA.Register(jobs.KindPublishScheduled, func(ctx context.Context, _ jobs.Record) jobs.Result {
			close(started)
			<-ctx.Done()
			return jobs.Retry(ctx.Err())
		})

		now := clk.Now().UTC()
		jobID, err := schedA.Enqueue(context.Background(), jobs.Job{
			Kind:        jobs.KindPublishScheduled,
			PayloadJSON: json.RawMessage(`{"op_id":"op_killed"}`),
		}, now)
		if err != nil {
			t.Fatalf("Enqueue: %v", err)
		}

		ctxA, cancelA := context.WithCancel(context.Background())
		doneA := make(chan struct{})
		go func() {
			defer close(doneA)
			_ = schedA.Run(ctxA)
		}()

		<-started
		// Kill worker A mid-handler!
		cancelA()
		<-doneA

		recAfterKill, err := schedA.Get(context.Background(), jobID)
		if err != nil {
			t.Fatalf("Get after kill: %v", err)
		}
		leaseUntil := recAfterKill.LeaseUntil
		if recAfterKill.State != jobs.StateRunning {
			t.Fatalf("state after kill = %s, want running", recAfterKill.State)
		}

		// Start worker B; it must wait until lease_until expires before running.
		cfgB := jobs.DefaultConfig()
		cfgB.OwnerID = "worker_b"
		schedB := jobs.New(db.DB, clk, ids, cfgB)
		var bRanAt time.Time
		var bCalls atomic.Int64
		schedB.Register(jobs.KindPublishScheduled, func(_ context.Context, _ jobs.Record) jobs.Result {
			bRanAt = clk.Now().UTC()
			bCalls.Add(1)
			return jobs.Done()
		})

		ctxB, cancelB := context.WithCancel(context.Background())
		doneB := make(chan struct{})
		go func() {
			defer close(doneB)
			_ = schedB.Run(ctxB)
		}()

		// Advance to 1m50s (before 2m lease expiry): B must not run yet.
		_ = clk.Sleep(context.Background(), time.Minute+50*time.Second)
		synctest.Wait()
		if bCalls.Load() != 0 {
			t.Fatalf("worker B ran before lease expiry")
		}

		// Advance past lease expiry.
		_ = clk.Sleep(context.Background(), 15*time.Second)
		synctest.Wait()
		cancelB()
		<-doneB

		if bCalls.Load() != 1 {
			t.Fatalf("worker B calls = %d, want 1", bCalls.Load())
		}
		if bRanAt.Before(leaseUntil) {
			t.Errorf("worker B ran at %v before lease_until %v", bRanAt, leaseUntil)
		}

		finalRec, err := schedB.Get(context.Background(), jobID)
		if err != nil {
			t.Fatalf("Get final: %v", err)
		}
		if finalRec.State != jobs.StateDone || finalRec.Attempts != 2 {
			t.Fatalf("final record = %+v, want state=done attempts=2", finalRec)
		}
	})
}

// T-14-01-8
// FR-094 AC2
func TestFlow_LongHandler_LeaseHeartbeat(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clk := clock.Real{}
		db := testkit.NewDB(t, store.WithClock(clk))
		ids := testkit.SeqIDGen()

		cfgA := jobs.DefaultConfig()
		cfgA.OwnerID = "worker_a"
		schedA := jobs.New(db.DB, clk, ids, cfgA)

		cfgB := jobs.DefaultConfig()
		cfgB.OwnerID = "worker_b"
		schedB := jobs.New(db.DB, clk, ids, cfgB)

		var calls atomic.Int64
		var leaseChanges atomic.Int64
		var jobID jobs.JobID

		longHandler := func(ctx context.Context, _ jobs.Record) jobs.Result {
			calls.Add(1)
			rec0, _ := schedA.Get(ctx, jobID)
			lastUntil := rec0.LeaseUntil
			for i := 0; i < 5; i++ {
				if err := clk.Sleep(ctx, time.Minute); err != nil {
					return jobs.Retry(err)
				}
				recNow, err := schedA.Get(ctx, jobID)
				if err == nil && recNow.LeaseUntil.After(lastUntil) {
					leaseChanges.Add(1)
					lastUntil = recNow.LeaseUntil
				}
			}
			return jobs.Done()
		}
		schedA.Register(jobs.KindPublishScheduled, longHandler)
		schedB.Register(jobs.KindPublishScheduled, longHandler)

		var err error
		jobID, err = schedA.Enqueue(context.Background(), jobs.Job{
			Kind:        jobs.KindPublishScheduled,
			PayloadJSON: json.RawMessage(`{"op_id":"op_long"}`),
		}, clk.Now().UTC())
		if err != nil {
			t.Fatalf("Enqueue: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); _ = schedA.Run(ctx) }()
		go func() { defer wg.Done(); _ = schedB.Run(ctx) }()

		_ = clk.Sleep(context.Background(), 5*time.Minute+5*time.Second)
		synctest.Wait()
		cancel()
		wg.Wait()

		if calls.Load() != 1 {
			t.Fatalf("handler calls = %d, want 1 (heartbeat must prevent double lease)", calls.Load())
		}
		if leaseChanges.Load() < 4 {
			t.Errorf("lease_until extensions observed = %d, want >= 4", leaseChanges.Load())
		}
		rec, err := schedA.Get(context.Background(), jobID)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if rec.State != jobs.StateDone {
			t.Errorf("state = %s, want done", rec.State)
		}
	})
}

// T-14-01-9
// FR-094 AC2
func TestFlow_RetryBackoff_HandlerError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clk := clock.Real{}
		db := testkit.NewDB(t, store.WithClock(clk))
		ids := testkit.SeqIDGen()
		sched := jobs.New(db.DB, clk, ids, jobs.DefaultConfig())

		var mu sync.Mutex
		var callTimes []time.Time
		sched.Register(jobs.KindPublishScheduled, func(_ context.Context, rec jobs.Record) jobs.Result {
			mu.Lock()
			callTimes = append(callTimes, clk.Now().UTC())
			n := len(callTimes)
			mu.Unlock()
			if n <= 2 {
				return jobs.Retry(errors.New("transient boom"))
			}
			return jobs.Done()
		})

		start := clk.Now().UTC()
		jobID, err := sched.Enqueue(context.Background(), jobs.Job{
			Kind:        jobs.KindPublishScheduled,
			PayloadJSON: json.RawMessage(`{"op_id":"op_retry"}`),
		}, start)
		if err != nil {
			t.Fatalf("Enqueue: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = sched.Run(ctx)
		}()

		// 30s + 60s = 90s total backoff across 2 retries.
		_ = clk.Sleep(context.Background(), 2*time.Minute)
		synctest.Wait()
		cancel()
		<-done

		mu.Lock()
		got := append([]time.Time(nil), callTimes...)
		mu.Unlock()
		if len(got) != 3 {
			t.Fatalf("call count = %d, want 3", len(got))
		}
		d1 := got[1].Sub(got[0])
		d2 := got[2].Sub(got[1])
		if d1 < 30*time.Second || d1 > 32*time.Second {
			t.Errorf("first retry delay = %v, want ~30s", d1)
		}
		if d2 < 60*time.Second || d2 > 62*time.Second {
			t.Errorf("second retry delay = %v, want ~60s", d2)
		}

		rec, err := sched.Get(context.Background(), jobID)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if rec.State != jobs.StateDone || rec.Attempts != 3 {
			t.Fatalf("record = %+v, want state=done attempts=3", rec)
		}
	})
}

// T-14-01-10
// FR-094 AC2
func TestFlow_MaxAttempts_HandlerAlwaysFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clk := clock.Real{}
		db := testkit.NewDB(t, store.WithClock(clk))
		ids := testkit.SeqIDGen()
		cfg := jobs.DefaultConfig()
		cfg.PollInterval = 30 * time.Second
		sched := jobs.New(db.DB, clk, ids, cfg)

		markers := testkit.MarkerSecrets()
		obs.DefaultRegistry().Register(markers.MetaToken)

		var calls atomic.Int64
		sched.Register(jobs.KindPublishScheduled, func(_ context.Context, _ jobs.Record) jobs.Result {
			calls.Add(1)
			return jobs.Retry(fmt.Errorf("upstream failed with access_token=%s secret=%s", markers.AppSecret, markers.MetaToken))
		})

		jobID, err := sched.Enqueue(context.Background(), jobs.Job{
			Kind:        jobs.KindPublishScheduled,
			PayloadJSON: json.RawMessage(`{"op_id":"op_fail"}`),
		}, clk.Now().UTC())
		if err != nil {
			t.Fatalf("Enqueue: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = sched.Run(ctx)
		}()

		// Backoffs for 5 attempts: 30s + 60s + 120s + 240s = 450s (~7.5m).
		_ = clk.Sleep(context.Background(), 10*time.Minute)
		synctest.Wait()
		cancel()
		<-done

		if calls.Load() != 5 {
			t.Fatalf("calls = %d, want 5", calls.Load())
		}
		rec, err := sched.Get(context.Background(), jobID)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if rec.State != jobs.StateFailed || rec.Attempts != 5 {
			t.Fatalf("record = %+v, want state=failed attempts=5", rec)
		}
		if rec.LastError == "" {
			t.Fatalf("expected non-empty last_error")
		}
		testkit.ScanForMarkers(t, "jobs.last_error", []byte(rec.LastError))
	})
}

// T-14-01-11
// FR-094 AC2
func TestFlow_RescheduleAt_KeepsAttempts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clk := clock.Real{}
		db := testkit.NewDB(t, store.WithClock(clk))
		ids := testkit.SeqIDGen()
		cfg := jobs.DefaultConfig()
		cfg.PollInterval = 30 * time.Second
		sched := jobs.New(db.DB, clk, ids, cfg)

		start := clk.Now().UTC()
		rescheduleTarget := start.Add(6 * time.Hour)

		var calls atomic.Int64
		var attemptsSeen []int
		sched.Register(jobs.KindPublishScheduled, func(_ context.Context, rec jobs.Record) jobs.Result {
			n := calls.Add(1)
			attemptsSeen = append(attemptsSeen, rec.Attempts)
			if n == 1 {
				return jobs.RescheduleAt(rescheduleTarget, errors.New("quota exceeded"))
			}
			return jobs.Done()
		})

		jobID, err := sched.Enqueue(context.Background(), jobs.Job{
			Kind:        jobs.KindPublishScheduled,
			PayloadJSON: json.RawMessage(`{"op_id":"op_resched"}`),
		}, start)
		if err != nil {
			t.Fatalf("Enqueue: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = sched.Run(ctx)
		}()

		// First run happens immediately and reschedules to +6h without consuming an attempt.
		_ = clk.Sleep(context.Background(), 5*time.Second)
		synctest.Wait()
		mid, err := sched.Get(context.Background(), jobID)
		if err != nil {
			t.Fatalf("Get mid: %v", err)
		}
		if mid.State != jobs.StatePending || mid.Attempts != 0 {
			t.Fatalf("after RescheduleAt: state=%s attempts=%d, want pending/0", mid.State, mid.Attempts)
		}
		if !mid.RunAt.Equal(rescheduleTarget) {
			t.Errorf("mid.RunAt = %v, want %v", mid.RunAt, rescheduleTarget)
		}

		// Advance to +6h + 2s so the rescheduled job finishes.
		_ = clk.Sleep(context.Background(), 6*time.Hour)
		synctest.Wait()
		cancel()
		<-done

		if calls.Load() != 2 {
			t.Fatalf("calls = %d, want 2", calls.Load())
		}
		finalRec, err := sched.Get(context.Background(), jobID)
		if err != nil {
			t.Fatalf("Get final: %v", err)
		}
		if finalRec.State != jobs.StateDone || finalRec.Attempts != 1 {
			t.Fatalf("final record = %+v, want state=done attempts=1", finalRec)
		}
	})
}
