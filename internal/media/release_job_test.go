package media_test

import (
	"context"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-14-04-4
// FR-055 AC2
func TestFlow_MediaReleaseJob_AfterPublished(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clk := clock.Real{}
		db := testkit.NewDB(t, store.WithClock(clk))
		ids := testkit.SeqIDGen()
		mem := media.NewMemHost("https://mem.media.test", clk)
		prober := media.NewProber(mem.RoundTripper(), clk)
		stager := media.NewStager(db.DB, mem, prober, nil, clk, ids)

		sched := jobs.New(db.DB, clk, ids, jobs.DefaultConfig())
		sched.Register(jobs.KindMediaRelease, media.NewReleaseHandler(stager))

		jpg := filepath.Join("..", "..", "testdata", "fixtures", "media", "ok_640x480.jpg")
		ctx := context.Background()
		staged, err := stager.StageFile(ctx, "pr_a", jpg, "")
		if err != nil {
			t.Fatalf("StageFile: %v", err)
		}
		if len(mem.Objects()) != 1 {
			t.Fatalf("expected 1 staged object in MemHost, got %d", len(mem.Objects()))
		}

		releaseAt := clk.Now().UTC().Add(media.DefaultReleaseDelay)
		jobID, err := media.EnqueueReleaseJob(ctx, sched, "pr_a", staged.ID, releaseAt)
		if err != nil {
			t.Fatalf("EnqueueReleaseJob: %v", err)
		}

		runCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = sched.Run(runCtx)
		}()

		// At t + release_delay - 1s: still staged.
		_ = clk.Sleep(ctx, media.DefaultReleaseDelay-time.Second)
		synctest.Wait()
		if len(mem.Objects()) != 1 {
			t.Fatalf("object released too early before release_delay")
		}

		// At t + release_delay + 2s: released from MemHost and marked released in SQLite.
		_ = clk.Sleep(ctx, 3*time.Second)
		synctest.Wait()
		cancel()
		<-done

		if len(mem.Objects()) != 0 {
			t.Fatalf("expected 0 objects in MemHost after release_delay, got %d", len(mem.Objects()))
		}
		got, err := stager.Get(ctx, "pr_a", staged.ID)
		if err != nil {
			t.Fatalf("stager.Get: %v", err)
		}
		if got.State != media.StateReleased {
			t.Errorf("state = %s, want released", got.State)
		}
		rec, err := sched.Get(ctx, jobID)
		if err != nil {
			t.Fatalf("sched.Get: %v", err)
		}
		if rec.State != jobs.StateDone {
			t.Errorf("job state = %s, want done", rec.State)
		}
	})
}

// T-14-04-5
// FR-055 AC2, NFR-REL-2
func TestFlow_MediaReleaseJob_Restart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clk := clock.Real{}
		db := testkit.NewDB(t, store.WithClock(clk))
		ids := testkit.SeqIDGen()
		mem := media.NewMemHost("https://mem.media.test", clk)
		prober := media.NewProber(mem.RoundTripper(), clk)
		stager := media.NewStager(db.DB, mem, prober, nil, clk, ids)

		sched1 := jobs.New(db.DB, clk, ids, jobs.DefaultConfig())
		sched1.Register(jobs.KindMediaRelease, media.NewReleaseHandler(stager))

		jpg := filepath.Join("..", "..", "testdata", "fixtures", "media", "ok_640x480.jpg")
		ctx := context.Background()
		staged, err := stager.StageFile(ctx, "pr_a", jpg, "")
		if err != nil {
			t.Fatalf("StageFile: %v", err)
		}

		releaseAt := clk.Now().UTC().Add(media.DefaultReleaseDelay)
		if _, err := media.EnqueueReleaseJob(ctx, sched1, "", staged.ID, releaseAt); err != nil {
			t.Fatalf("EnqueueReleaseJob: %v", err)
		}

		// Run scheduler 1 for half the delay, then stop it (simulating restart).
		ctx1, cancel1 := context.WithCancel(ctx)
		done1 := make(chan struct{})
		go func() {
			defer close(done1)
			_ = sched1.Run(ctx1)
		}()
		_ = clk.Sleep(ctx, media.DefaultReleaseDelay/2)
		cancel1()
		<-done1

		if len(mem.Objects()) != 1 {
			t.Fatalf("object released prematurely before restart")
		}

		// Start scheduler 2 on the same DB; it must release at release_delay.
		sched2 := jobs.New(db.DB, clk, ids, jobs.DefaultConfig())
		sched2.Register(jobs.KindMediaRelease, media.NewReleaseHandler(stager))
		ctx2, cancel2 := context.WithCancel(ctx)
		done2 := make(chan struct{})
		go func() {
			defer close(done2)
			_ = sched2.Run(ctx2)
		}()

		_ = clk.Sleep(ctx, media.DefaultReleaseDelay/2+2*time.Second)
		synctest.Wait()
		cancel2()
		<-done2

		if len(mem.Objects()) != 0 {
			t.Fatalf("expected 0 objects in MemHost after restart + release_delay, got %d", len(mem.Objects()))
		}
		got, err := stager.Get(ctx, "pr_a", staged.ID)
		if err != nil {
			t.Fatalf("stager.Get: %v", err)
		}
		if got.State != media.StateReleased {
			t.Errorf("state = %s, want released", got.State)
		}
	})
}
