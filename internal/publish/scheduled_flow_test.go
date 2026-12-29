package publish_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

func newScheduledTestCodec() confirm.StateCodec {
	return confirm.NewStateCodec(bytes.Repeat([]byte{0x5A}, 32))
}

func newTestScheduler(e *testEnv, owner string, codec *confirm.StateCodec) *jobs.Scheduler {
	cfg := jobs.DefaultConfig()
	cfg.OwnerID = owner
	cfg.PollInterval = 30 * time.Second
	sched := jobs.New(e.db.DB, e.clk, e.idg, cfg)
	sched.Register(jobs.KindPublishScheduled, publish.NewScheduledHandler(publish.ScheduledDeps{
		DB:       e.db.DB,
		Exec:     e.exec,
		Guard:    e.guard,
		Accounts: e.accounts,
		Codec:    codec,
		Enqueuer: sched,
		Notifier: e.notifier,
		Clock:    e.clk,
	}))
	sched.Register(jobs.KindReconcile, publish.NewReconcileHandler(e.rec))
	return sched
}

func schedulePost(t testing.TB, e *testEnv, sched *jobs.Scheduler, codec *confirm.StateCodec, text string, runAt time.Time) (domain.Operation, jobs.JobID) {
	t.Helper()
	ctx := context.Background()
	op, approval := prepareAndApprove(t, e, domain.PostIntent{Text: text})
	schedOp, jobID, err := e.opsSvc.Schedule(ctx, approval, runAt, codec, sched)
	if err != nil {
		t.Fatalf("opsSvc.Schedule(%s): %v", op.ID, err)
	}
	return schedOp, jobID
}

// T-14-03-1
// FR-094 AC1
func TestFlow_ScheduledPublish_NoFault(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		codec := newScheduledTestCodec()
		sched := newTestScheduler(e, "worker_1", &codec)

		runAt := e.clk.Now().UTC().Add(24 * time.Hour)
		op, _ := schedulePost(t, e, sched, &codec, "hello scheduled future", runAt)

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = sched.Run(ctx)
		}()

		// Before runAt: zero Meta write calls.
		_ = e.clk.Sleep(context.Background(), 23*time.Hour+59*time.Minute)
		synctest.Wait()
		if n := countCalls(e.mf.Inspect().Calls(), "threads_create"); n != 0 {
			t.Fatalf("threads_create calls before schedule_at = %d, want 0", n)
		}

		// Advance past runAt: publishes once.
		_ = e.clk.Sleep(context.Background(), 2*time.Minute)
		synctest.Wait()
		cancel()
		<-done

		got, err := e.db.Operations().Get(context.Background(), op.ID)
		if err != nil {
			t.Fatalf("Get op: %v", err)
		}
		if got.Phase != domain.PUBLISHED {
			t.Fatalf("phase = %s, want PUBLISHED (error=%s)", got.Phase, got.ErrorJSON)
		}
		calls := e.mf.Inspect().Calls()
		if n := countCalls(calls, "threads_create"); n != 1 {
			t.Errorf("threads_create calls = %d, want 1", n)
		}
		if n := countCalls(calls, "threads_publish"); n != 1 {
			t.Errorf("threads_publish calls = %d, want 1", n)
		}

		var qState string
		if err := e.db.SQL().QueryRow(`SELECT state FROM quota_ledger WHERE op_id = ? AND state = 'committed'`, op.ID).Scan(&qState); err != nil {
			t.Fatalf("expected committed quota reservation for %s: %v", op.ID, err)
		}
	})
}

// T-14-03-2
// FR-094 AC2
func TestFlow_ScheduledPublish_WorkerKilledAfterContainer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var statusCalls atomic.Int64
		hitContainerStatus := make(chan struct{})
		releaseStatus := make(chan struct{})

		e := newTestEnv(t, envOpts{
			rtWrap: func(next http.RoundTripper) http.RoundTripper {
				return roundTripperFunc(func(req *http.Request) (*http.Response, error) {
					if req.Method == http.MethodGet && strings.Contains(req.URL.RawQuery, "status") {
						if statusCalls.Add(1) == 1 {
							close(hitContainerStatus)
							select {
							case <-releaseStatus:
							case <-req.Context().Done():
								return nil, req.Context().Err()
							}
						}
					}
					return next.RoundTrip(req)
				})
			},
		})
		codec := newScheduledTestCodec()
		schedA := newTestScheduler(e, "worker_a", &codec)

		runAt := e.clk.Now().UTC().Add(time.Minute)
		op, _ := schedulePost(t, e, schedA, &codec, "survive kill after container", runAt)

		ctxA, cancelA := context.WithCancel(context.Background())
		doneA := make(chan struct{})
		go func() {
			defer close(doneA)
			_ = schedA.Run(ctxA)
		}()

		// Wait until worker A has created the container and entered ContainerStatus polling.
		<-hitContainerStatus
		cancelA()
		close(releaseStatus)
		<-doneA

		mid, err := e.db.Operations().Get(context.Background(), op.ID)
		if err != nil {
			t.Fatalf("Get mid: %v", err)
		}
		if mid.Phase != domain.CONTAINER_CREATED {
			t.Fatalf("phase after worker A kill = %s, want CONTAINER_CREATED", mid.Phase)
		}

		// Start worker B; after lease expiry it must resume with the exact same container (0 new creates).
		schedB := newTestScheduler(e, "worker_b", &codec)
		ctxB, cancelB := context.WithCancel(context.Background())
		doneB := make(chan struct{})
		go func() {
			defer close(doneB)
			_ = schedB.Run(ctxB)
		}()

		_ = e.clk.Sleep(context.Background(), 3*time.Minute)
		synctest.Wait()
		cancelB()
		<-doneB

		finalOp, err := e.db.Operations().Get(context.Background(), op.ID)
		if err != nil {
			t.Fatalf("Get final: %v", err)
		}
		if finalOp.Phase != domain.PUBLISHED {
			t.Fatalf("final phase = %s, want PUBLISHED (err=%s)", finalOp.Phase, finalOp.ErrorJSON)
		}
		calls := e.mf.Inspect().Calls()
		if n := countCalls(calls, "threads_create"); n != 1 {
			t.Errorf("threads_create calls = %d, want 1 (must not create second container)", n)
		}
		if n := len(e.mf.Inspect().Containers(metafake.OneAccountID)); n != 1 {
			t.Errorf("containers = %d, want 1", n)
		}
		if n := countCalls(calls, "threads_publish"); n != 1 {
			t.Errorf("threads_publish calls = %d, want 1", n)
		}
	})
}

// T-14-03-3
// FR-094 AC2, NFR-REL-1
func TestFlow_ScheduledPublish_DropAfterCommit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		e.mf.Faults().Add(metafake.Fault{Kind: metafake.DropAfterCommit, Endpoint: "threads_publish", Times: 1})

		codec := newScheduledTestCodec()
		sched := newTestScheduler(e, "worker_1", &codec)

		runAt := e.clk.Now().UTC().Add(time.Minute)
		op, _ := schedulePost(t, e, sched, &codec, "drop after commit scheduled", runAt)

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = sched.Run(ctx)
		}()

		// Advance past runAt and allow reconcile job to resolve OUTCOME_UNKNOWN -> PUBLISHED.
		_ = e.clk.Sleep(context.Background(), 5*time.Minute)
		synctest.Wait()
		cancel()
		<-done

		finalOp, err := e.db.Operations().Get(context.Background(), op.ID)
		if err != nil {
			t.Fatalf("Get final: %v", err)
		}
		if finalOp.Phase != domain.PUBLISHED {
			t.Fatalf("final phase = %s, want PUBLISHED (err=%s)", finalOp.Phase, finalOp.ErrorJSON)
		}
		if n := len(e.mf.Inspect().Posts(metafake.OneAccountID)); n != 1 {
			t.Errorf("metafake posts = %d, want 1", n)
		}
	})
}

// T-14-03-4
// FR-094 AC3
func TestFlow_ScheduledPublish_QuotaReschedule(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		codec := newScheduledTestCodec()
		sched := newTestScheduler(e, "worker_1", &codec)

		now := e.clk.Now().UTC()
		scheduleAt := now.Add(24 * time.Hour)
		op, _ := schedulePost(t, e, sched, &codec, "quota rescheduled post", scheduleAt)

		// Pre-fill 250 committed posts entries with oldest at scheduleAt - 20h,
		// so resets_at = scheduleAt + 4h (within the 24h reschedule window).
		oldest := scheduleAt.Add(-20 * time.Hour)
		for i := 0; i < 250; i++ {
			atStr := oldest.Add(time.Duration(i) * time.Second).UTC().Format("2006-01-02T15:04:05.000000000Z")
			if _, err := e.db.SQL().Exec(
				`INSERT INTO quota_ledger (id, account_id, bucket, at, op_id, state) VALUES (?, ?, ?, ?, ?, 'committed')`,
				fmt.Sprintf("ql_fill_%d", i), e.acct.ID, string(domain.BucketPosts), atStr, fmt.Sprintf("op_prev_%d", i),
			); err != nil {
				t.Fatalf("seed quota row %d: %v", i, err)
			}
		}

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = sched.Run(ctx)
		}()

		// Advance to scheduleAt + 5m: quota is full, so job reschedules to scheduleAt + 4h.
		_ = e.clk.Sleep(context.Background(), 24*time.Hour+5*time.Minute)
		synctest.Wait()

		midOp, err := e.db.Operations().Get(context.Background(), op.ID)
		if err != nil {
			t.Fatalf("Get mid: %v", err)
		}
		if midOp.Phase != domain.SCHEDULED {
			t.Fatalf("phase after quota reschedule = %s, want SCHEDULED", midOp.Phase)
		}
		if n := countCalls(e.mf.Inspect().Calls(), "threads_create"); n != 0 {
			t.Fatalf("threads_create calls while quota exhausted = %d, want 0", n)
		}

		var reschedEvents int
		if err := e.db.SQL().QueryRow(
			`SELECT COUNT(*) FROM operation_events WHERE op_id = ? AND detail_json LIKE '%"rescheduled"%'`,
			op.ID,
		).Scan(&reschedEvents); err != nil {
			t.Fatalf("query rescheduled event: %v", err)
		}
		if reschedEvents == 0 {
			t.Errorf("expected rescheduled operation_events row")
		}

		// Advance to scheduleAt + 4h + 1m: oldest entry expires out of 24h window, post publishes once.
		_ = e.clk.Sleep(context.Background(), 4*time.Hour)
		synctest.Wait()
		cancel()
		<-done

		finalOp, err := e.db.Operations().Get(context.Background(), op.ID)
		if err != nil {
			t.Fatalf("Get final: %v", err)
		}
		if finalOp.Phase != domain.PUBLISHED {
			t.Fatalf("final phase = %s, want PUBLISHED (err=%s)", finalOp.Phase, finalOp.ErrorJSON)
		}
		if n := countCalls(e.mf.Inspect().Calls(), "threads_publish"); n != 1 {
			t.Errorf("threads_publish calls = %d, want 1", n)
		}
	})
}

// T-14-03-5
// FR-094 AC3
func TestFlow_ScheduledPublish_QuotaWindowExceeded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		codec := newScheduledTestCodec()
		sched := newTestScheduler(e, "worker_1", &codec)

		now := e.clk.Now().UTC()
		scheduleAt := now.Add(time.Hour)
		op, _ := schedulePost(t, e, sched, &codec, "quota window exceeded post", scheduleAt)

		// Fill 250 committed posts with oldest at scheduleAt + 2h (simulated by refilling at scheduleAt+4h:
		// first fill oldest at scheduleAt - 20h -> reschedules to scheduleAt + 4h;
		// then at scheduleAt + 2h we insert 250 fresh entries at scheduleAt + 2h so resets_at = scheduleAt + 26h > scheduleAt + 24h!).
		oldest := scheduleAt.Add(-20 * time.Hour)
		for i := 0; i < 250; i++ {
			atStr := oldest.Add(time.Duration(i) * time.Second).UTC().Format("2006-01-02T15:04:05.000000000Z")
			if _, err := e.db.SQL().Exec(
				`INSERT INTO quota_ledger (id, account_id, bucket, at, op_id, state) VALUES (?, ?, ?, ?, ?, 'committed')`,
				fmt.Sprintf("ql_a_%d", i), e.acct.ID, string(domain.BucketPosts), atStr, fmt.Sprintf("op_a_%d", i),
			); err != nil {
				t.Fatalf("seed quota batch 1: %v", err)
			}
		}

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = sched.Run(ctx)
		}()

		// Advance past scheduleAt: first attempt reschedules to scheduleAt + 4h.
		_ = e.clk.Sleep(context.Background(), 2*time.Hour)
		synctest.Wait()

		// Now delete old batch and fill 250 entries at scheduleAt + 2h so next resets_at = scheduleAt + 26h (> scheduleAt + 24h).
		_, _ = e.db.SQL().Exec(`DELETE FROM quota_ledger WHERE id LIKE 'ql_a_%'`)
		newOldest := scheduleAt.Add(2 * time.Hour)
		for i := 0; i < 250; i++ {
			atStr := newOldest.Add(time.Duration(i) * time.Second).UTC().Format("2006-01-02T15:04:05.000000000Z")
			if _, err := e.db.SQL().Exec(
				`INSERT INTO quota_ledger (id, account_id, bucket, at, op_id, state) VALUES (?, ?, ?, ?, ?, 'committed')`,
				fmt.Sprintf("ql_b_%d", i), e.acct.ID, string(domain.BucketPosts), atStr, fmt.Sprintf("op_b_%d", i),
			); err != nil {
				t.Fatalf("seed quota batch 2: %v", err)
			}
		}

		// Advance past scheduleAt + 4h: window exceeded -> FAILED + operation_failed notification.
		_ = e.clk.Sleep(context.Background(), 4*time.Hour)
		synctest.Wait()
		cancel()
		<-done

		finalOp, err := e.db.Operations().Get(context.Background(), op.ID)
		if err != nil {
			t.Fatalf("Get final: %v", err)
		}
		if finalOp.Phase != domain.FAILED {
			t.Fatalf("final phase = %s, want FAILED", finalOp.Phase)
		}
		oe, ok := publish.ParseOpError(finalOp)
		if !ok {
			t.Fatalf("expected error_json on FAILED op")
		}
		if oe.Kind != string(errs.CodeQuotaExceeded) {
			t.Errorf("error.kind = %q, want %q", oe.Kind, errs.CodeQuotaExceeded)
		}
		if oe.Details["reason"] != "reschedule_window_exceeded" {
			t.Errorf("details.reason = %v, want reschedule_window_exceeded", oe.Details["reason"])
		}

		notifs := e.notifier.Notifications()
		foundFailedNotif := false
		for _, n := range notifs {
			if n.Kind == publish.NotificationKindOperationFailed && n.OpID == op.ID {
				foundFailedNotif = true
			}
		}
		if !foundFailedNotif {
			t.Errorf("expected operation_failed notification for %s, got %+v", op.ID, notifs)
		}
	})
}

// T-14-03-6
// FR-094 AC1
func TestFlow_ScheduledPublish_TokenExpired(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		codec := newScheduledTestCodec()
		sched := newTestScheduler(e, "worker_1", &codec)

		runAt := e.clk.Now().UTC().Add(time.Minute)
		op, _ := schedulePost(t, e, sched, &codec, "token expired post", runAt)

		// Mark account reauth_required before scheduled run.
		if err := e.accounts.SetStatus(context.Background(), testPrincipal, e.acct.ID, accounts.StatusReauthRequired); err != nil {
			t.Fatalf("SetStatus(reauth_required): %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = sched.Run(ctx)
		}()

		_ = e.clk.Sleep(context.Background(), 2*time.Minute)
		synctest.Wait()
		cancel()
		<-done

		finalOp, err := e.db.Operations().Get(context.Background(), op.ID)
		if err != nil {
			t.Fatalf("Get final: %v", err)
		}
		if finalOp.Phase != domain.FAILED {
			t.Fatalf("final phase = %s, want FAILED", finalOp.Phase)
		}
		oe, ok := publish.ParseOpError(finalOp)
		if !ok || oe.Kind != string(errs.CodeReauthRequired) {
			t.Fatalf("error = %+v, want kind=reauth_required", oe)
		}
		if n := countCalls(e.mf.Inspect().Calls(), "threads_publish"); n != 0 {
			t.Errorf("threads_publish calls = %d, want 0", n)
		}
		foundFailed := false
		for _, n := range e.notifier.Notifications() {
			if n.Kind == publish.NotificationKindOperationFailed && n.OpID == op.ID {
				foundFailed = true
			}
		}
		if !foundFailed {
			t.Errorf("expected operation_failed notification")
		}
	})
}

// T-14-03-7
// FR-094 AC1, NFR-SAFE-1
func TestFlow_ScheduledPublish_DigestTampered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		codec := newScheduledTestCodec()
		sched := newTestScheduler(e, "worker_1", &codec)

		runAt := e.clk.Now().UTC().Add(time.Minute)
		op, _ := schedulePost(t, e, sched, &codec, "tampered digest post", runAt)

		// Tamper with payload_digest directly in SQLite.
		if _, err := e.db.SQL().Exec(`UPDATE operations SET payload_digest = 'sha256:tampered' WHERE id = ?`, op.ID); err != nil {
			t.Fatalf("tamper payload_digest: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = sched.Run(ctx)
		}()

		_ = e.clk.Sleep(context.Background(), 2*time.Minute)
		synctest.Wait()
		cancel()
		<-done

		finalOp, err := e.db.Operations().Get(context.Background(), op.ID)
		if err != nil {
			t.Fatalf("Get final: %v", err)
		}
		if finalOp.Phase != domain.FAILED {
			t.Fatalf("final phase = %s, want FAILED", finalOp.Phase)
		}
		oe, ok := publish.ParseOpError(finalOp)
		if !ok || oe.Kind != string(errs.CodeConfirmationMismatch) {
			t.Fatalf("error = %+v, want kind=confirmation_mismatch", oe)
		}
		if n := len(e.mf.Inspect().Calls()); n != 0 {
			t.Errorf("Meta calls = %d, want 0", n)
		}
	})
}

// T-14-03-8
// FR-094 AC2
func TestFlow_ScheduledPublish_CancelledAfterLease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		codec := newScheduledTestCodec()
		sched := newTestScheduler(e, "worker_1", &codec)

		runAt := e.clk.Now().UTC().Add(time.Minute)
		op, _ := schedulePost(t, e, sched, &codec, "cancel after lease", runAt)

		// Advance until due, force-lease as owner "test" before cancelling the op, then let lease expire.
		_ = e.clk.Sleep(context.Background(), time.Minute+time.Second)
		if _, ok, err := sched.LeaseDue(context.Background(), "test"); err != nil || !ok {
			t.Fatalf("LeaseDue(test): ok=%v err=%v", ok, err)
		}
		if _, err := e.opsSvc.Cancel(context.Background(), op.ID, "human:"+testPrincipal, "changed_mind"); err != nil {
			t.Fatalf("Cancel: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = sched.Run(ctx)
		}()

		// Advance past the 2m lease expiry so worker_1 reclaims and sees CANCELLED -> Done with 0 Meta calls.
		_ = e.clk.Sleep(context.Background(), 3*time.Minute)
		synctest.Wait()
		cancel()
		<-done

		finalOp, err := e.db.Operations().Get(context.Background(), op.ID)
		if err != nil {
			t.Fatalf("Get final: %v", err)
		}
		if finalOp.Phase != domain.CANCELLED {
			t.Fatalf("phase = %s, want CANCELLED", finalOp.Phase)
		}
		if n := len(e.mf.Inspect().Calls()); n != 0 {
			t.Errorf("Meta calls = %d, want 0", n)
		}
	})
}

// T-14-03-9
// FR-094 AC2
func TestFlow_Resume_PhaseMatrix(t *testing.T) {
	cases := []struct {
		name           string
		startPhase     domain.Phase
		wantPhase      domain.Phase
		wantCreates    int
		wantPublishes  int
		seedContainer  bool
	}{
		{name: "APPROVED", startPhase: domain.APPROVED, wantPhase: domain.PUBLISHED, wantCreates: 1, wantPublishes: 1},
		{name: "CONTAINER_CREATED", startPhase: domain.CONTAINER_CREATED, wantPhase: domain.PUBLISHED, wantCreates: 0, wantPublishes: 1, seedContainer: true},
		{name: "CONTAINER_READY", startPhase: domain.CONTAINER_READY, wantPhase: domain.PUBLISHED, wantCreates: 0, wantPublishes: 1, seedContainer: true},
		{name: "PUBLISHING", startPhase: domain.PUBLISHING, wantPhase: domain.OUTCOME_UNKNOWN, wantCreates: 0, wantPublishes: 0, seedContainer: true},
		{name: "PUBLISHED", startPhase: domain.PUBLISHED, wantPhase: domain.PUBLISHED, wantCreates: 0, wantPublishes: 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newTestEnv(t, envOpts{})
				ctx := context.Background()
				op, approval := prepareAndApprove(t, e, domain.PostIntent{Text: "resume " + tc.name})

				var containerID string
				if tc.seedContainer {
					var err error
					containerID, err = e.api.CreateContainer(ctx, metafake.OneAccountToken, metafake.OneAccountID, threadsCreateText("resume "+tc.name))
					if err != nil {
						t.Fatalf("seed CreateContainer: %v", err)
					}
					recBytes, _ := json.Marshal(publish.ContainerRecord{ContainerID: containerID})
					if err := e.db.Operations().Transition(ctx, op.ID, domain.APPROVED, domain.CONTAINER_CREATED, store.OpPatch{
						ContainerIDsJSON: string(recBytes),
					}); err != nil {
						t.Fatalf("transition to CONTAINER_CREATED: %v", err)
					}
					if tc.startPhase == domain.CONTAINER_READY || tc.startPhase == domain.PUBLISHING {
						// Advance metafake container status to FINISHED so CONTAINER_READY reflects reality.
						for i := 0; i < 30; i++ {
							st, stErr := e.api.ContainerStatus(ctx, metafake.OneAccountToken, containerID)
							if stErr == nil && st.Status == "FINISHED" {
								break
							}
							_ = e.clk.Sleep(ctx, 2*time.Second)
						}
						if err := e.db.Operations().Transition(ctx, op.ID, domain.CONTAINER_CREATED, domain.CONTAINER_READY, store.OpPatch{}); err != nil {
							t.Fatalf("transition to CONTAINER_READY: %v", err)
						}
					}
					if tc.startPhase == domain.PUBLISHING {
						if err := e.db.Operations().Transition(ctx, op.ID, domain.CONTAINER_READY, domain.PUBLISHING, store.OpPatch{}); err != nil {
							t.Fatalf("transition to PUBLISHING: %v", err)
						}
					}
				} else if tc.startPhase == domain.PUBLISHED {
					if _, err := e.exec.Execute(ctx, approval); err != nil {
						t.Fatalf("seed Execute: %v", err)
					}
				}

				startCalls := len(e.mf.Inspect().Calls())
				resOp, err := e.exec.Resume(ctx, approval)
				if err != nil {
					t.Fatalf("Resume(%s): %v", tc.name, err)
				}
				if resOp.Phase != tc.wantPhase {
					t.Errorf("phase = %s, want %s (error=%s)", resOp.Phase, tc.wantPhase, resOp.ErrorJSON)
				}
				calls := e.mf.Inspect().Calls()
				if got := countCallsAfter(calls, startCalls, "threads_create"); got != tc.wantCreates {
					t.Errorf("threads_create calls after resume = %d, want %d", got, tc.wantCreates)
				}
				if got := countCallsAfter(calls, startCalls, "threads_publish"); got != tc.wantPublishes {
					t.Errorf("threads_publish calls after resume = %d, want %d", got, tc.wantPublishes)
				}
			})
		})
	}
}

// T-14-04-1
// FR-043 AC1
func TestFlow_ReconcileJob_StartupSweep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		ctx := context.Background()
		codec := newScheduledTestCodec()
		sched := newTestScheduler(e, "worker_1", &codec)

		// Seed two ops stuck in PUBLISHING with posts already committed in metafake (DropAfterCommit).
		var opIDs []string
		for i := 0; i < 2; i++ {
			op, _ := prepareAndApprove(t, e, domain.PostIntent{Text: fmt.Sprintf("stuck publish %d", i)})
			cid, err := e.api.CreateContainer(ctx, metafake.OneAccountToken, metafake.OneAccountID, threadsCreateText(fmt.Sprintf("stuck publish %d", i)))
			if err != nil {
				t.Fatalf("CreateContainer %d: %v", i, err)
			}
			// Simulate Meta having already committed the publish (DropAfterCommit).
			e.mf.Faults().Add(metafake.Fault{Kind: metafake.DropAfterCommit, Endpoint: "threads_publish", Times: 1})
			_, _ = e.api.Publish(ctx, metafake.OneAccountToken, metafake.OneAccountID, cid)

			recBytes, _ := json.Marshal(publish.ContainerRecord{ContainerID: cid})
			_ = e.db.Operations().Transition(ctx, op.ID, domain.APPROVED, domain.CONTAINER_CREATED, store.OpPatch{ContainerIDsJSON: string(recBytes)})
			_ = e.db.Operations().Transition(ctx, op.ID, domain.CONTAINER_CREATED, domain.CONTAINER_READY, store.OpPatch{})
			_ = e.db.Operations().Transition(ctx, op.ID, domain.CONTAINER_READY, domain.PUBLISHING, store.OpPatch{})
			opIDs = append(opIDs, op.ID)
		}

		// Advance past publish_timeout (2m).
		_ = e.clk.Sleep(ctx, 3*time.Minute)

		enqueued, err := publish.StartupSweep(ctx, e.rec, sched)
		if err != nil {
			t.Fatalf("StartupSweep: %v", err)
		}
		if enqueued != 2 {
			t.Fatalf("StartupSweep enqueued = %d, want 2", enqueued)
		}

		// Both should now be OUTCOME_UNKNOWN with 2 reconcile jobs.
		var jobCount int
		if err := e.db.SQL().QueryRow(`SELECT COUNT(*) FROM jobs WHERE kind = ?`, string(jobs.KindReconcile)).Scan(&jobCount); err != nil {
			t.Fatalf("count reconcile jobs: %v", err)
		}
		if jobCount != 2 {
			t.Fatalf("reconcile jobs = %d, want 2", jobCount)
		}

		runCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = sched.Run(runCtx)
		}()

		_ = e.clk.Sleep(ctx, 10*time.Second)
		synctest.Wait()
		cancel()
		<-done

		for _, id := range opIDs {
			got, err := e.db.Operations().Get(ctx, id)
			if err != nil {
				t.Fatalf("Get %s: %v", id, err)
			}
			if got.Phase != domain.PUBLISHED {
				t.Errorf("op %s phase = %s, want PUBLISHED", id, got.Phase)
			}
		}
		if n := len(e.mf.Inspect().Posts(metafake.OneAccountID)); n != 2 {
			t.Errorf("metafake posts = %d, want 2", n)
		}
	})
}

// T-14-04-2
// FR-043 AC1, NFR-REL-2
func TestFlow_ReconcileJob_RestartNoDuplicateJobs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		ctx := context.Background()
		codec := newScheduledTestCodec()
		sched := newTestScheduler(e, "worker_1", &codec)

		op, _ := prepareAndApprove(t, e, domain.PostIntent{Text: "restart dedupe reconcile"})
		recBytes, _ := json.Marshal(publish.ContainerRecord{ContainerID: "c_stuck"})
		_ = e.db.Operations().Transition(ctx, op.ID, domain.APPROVED, domain.CONTAINER_CREATED, store.OpPatch{ContainerIDsJSON: string(recBytes)})
		_ = e.db.Operations().Transition(ctx, op.ID, domain.CONTAINER_CREATED, domain.CONTAINER_READY, store.OpPatch{})
		_ = e.db.Operations().Transition(ctx, op.ID, domain.CONTAINER_READY, domain.PUBLISHING, store.OpPatch{})

		_ = e.clk.Sleep(ctx, 3*time.Minute)

		// Simulate 3 restarts calling StartupSweep before the job runs.
		for i := 0; i < 3; i++ {
			if _, err := publish.StartupSweep(ctx, e.rec, sched); err != nil {
				t.Fatalf("StartupSweep #%d: %v", i+1, err)
			}
		}

		var jobCount int
		if err := e.db.SQL().QueryRow(`SELECT COUNT(*) FROM jobs WHERE kind = ?`, string(jobs.KindReconcile)).Scan(&jobCount); err != nil {
			t.Fatalf("count reconcile jobs: %v", err)
		}
		if jobCount != 1 {
			t.Fatalf("reconcile jobs after 3 restarts = %d, want 1", jobCount)
		}
	})
}

// T-14-04-3
// FR-043 AC2, NFR-REL-1
func TestFlow_ReconcileJob_NetworkDown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		ctx := context.Background()
		codec := newScheduledTestCodec()
		sched := newTestScheduler(e, "worker_1", &codec)

		op, _ := prepareAndApprove(t, e, domain.PostIntent{Text: "network down reconcile"})
		cid, err := e.api.CreateContainer(ctx, metafake.OneAccountToken, metafake.OneAccountID, threadsCreateText("network down reconcile"))
		if err != nil {
			t.Fatalf("CreateContainer: %v", err)
		}
		recBytes, _ := json.Marshal(publish.ContainerRecord{ContainerID: cid})
		_ = e.db.Operations().Transition(ctx, op.ID, domain.APPROVED, domain.CONTAINER_CREATED, store.OpPatch{ContainerIDsJSON: string(recBytes)})
		_ = e.db.Operations().Transition(ctx, op.ID, domain.CONTAINER_CREATED, domain.CONTAINER_READY, store.OpPatch{})
		_ = e.db.Operations().Transition(ctx, op.ID, domain.CONTAINER_READY, domain.PUBLISHING, store.OpPatch{})
		_ = e.db.Operations().Transition(ctx, op.ID, domain.PUBLISHING, domain.OUTCOME_UNKNOWN, store.OpPatch{})

		// Persistent Timeout fault on container_status across all 5 reconcile attempts.
		e.mf.Faults().Add(metafake.Fault{Kind: metafake.Timeout, Endpoint: "container_status", Times: 100})

		jobID, err := publish.EnqueueReconcileJob(ctx, sched, op.ID, e.clk.Now().UTC())
		if err != nil {
			t.Fatalf("EnqueueReconcileJob: %v", err)
		}

		runCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = sched.Run(runCtx)
		}()

		// 5 attempts with 10s call timeouts + backoffs (30s+60s+120s+240s = 450s) -> 15m covers all.
		_ = e.clk.Sleep(ctx, 15*time.Minute)
		synctest.Wait()
		cancel()
		<-done

		finalOp, err := e.db.Operations().Get(ctx, op.ID)
		if err != nil {
			t.Fatalf("Get final op: %v", err)
		}
		if finalOp.Phase != domain.OUTCOME_UNKNOWN {
			t.Errorf("op phase = %s, want OUTCOME_UNKNOWN", finalOp.Phase)
		}

		finalJob, err := sched.Get(ctx, jobID)
		if err != nil {
			t.Fatalf("Get final job: %v", err)
		}
		if finalJob.State != jobs.StateFailed || finalJob.Attempts != 5 {
			t.Errorf("job = (state=%s attempts=%d), want (failed, 5)", finalJob.State, finalJob.Attempts)
		}

		exhaustedNotifs := 0
		for _, n := range e.notifier.Notifications() {
			if n.Kind == publish.NotificationKindReconcileExhausted && n.OpID == op.ID {
				exhaustedNotifs++
			}
		}
		if exhaustedNotifs != 1 {
			t.Errorf("reconcile_exhausted notifications = %d, want 1", exhaustedNotifs)
		}
	})
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func threadsCreateText(text string) threads.CreateContainerRequest {
	return threads.CreateContainerRequest{
		MediaType: "TEXT",
		Text:      text,
	}
}

func newTestSchedulerWithGrace(e *testEnv, owner string, codec *confirm.StateCodec, auditLog *audit.Log, grace time.Duration) *jobs.Scheduler {
	cfg := jobs.DefaultConfig()
	cfg.OwnerID = owner
	cfg.PollInterval = 30 * time.Second
	sched := jobs.New(e.db.DB, e.clk, e.idg, cfg)
	sched.Register(jobs.KindPublishScheduled, publish.NewScheduledHandler(publish.ScheduledDeps{
		DB:          e.db.DB,
		Exec:        e.exec,
		Guard:       e.guard,
		Accounts:    e.accounts,
		Codec:       codec,
		Enqueuer:    sched,
		Notifier:    e.notifier,
		AuditLog:    auditLog,
		MissedGrace: grace,
		Clock:       e.clk,
	}))
	sched.Register(jobs.KindReconcile, publish.NewReconcileHandler(e.rec))
	return sched
}

// TestFlow_ScheduledPublish_MissedGraceWindow_Threads verifies STORY-21-02 / FR-203:
// a scheduled job claimed past schedule_at + missed_grace_minutes transitions SCHEDULED -> MISSED,
// appends a hash-chained ActionPublishMissed audit entry, and makes zero Meta HTTP calls.
func TestFlow_ScheduledPublish_MissedGraceWindow_Threads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		ctx := context.Background()
		codec := newScheduledTestCodec()
		auditLog := audit.NewLog(e.db.DB, audit.WithClock(e.clk))
		sched := newTestSchedulerWithGrace(e, "worker_1", &codec, auditLog, 60*time.Minute)

		runAt := e.clk.Now().UTC().Add(1 * time.Hour)
		op, _ := schedulePost(t, e, sched, &codec, "too late to publish", runAt)

		// Simulate offline daemon waking up 61 minutes past schedule_at (> 60m grace).
		_ = e.clk.Sleep(ctx, 2*time.Hour+time.Minute)

		if _, err := sched.RunOnce(ctx); err != nil {
			t.Fatalf("RunOnce: %v", err)
		}

		got, err := e.db.Operations().Get(ctx, op.ID)
		if err != nil {
			t.Fatalf("Get op: %v", err)
		}
		if got.Phase != domain.MISSED {
			t.Fatalf("phase = %s, want MISSED (error=%s)", got.Phase, got.ErrorJSON)
		}
		if n := len(e.mf.Inspect().Calls()); n != 0 {
			t.Errorf("Meta HTTP calls = %d, want 0", n)
		}

		// Verify hash-chained audit log integrity and ActionPublishMissed entry.
		if _, _, err := audit.Verify(ctx, e.db.DB); err != nil {
			t.Fatalf("audit.Verify: %v", err)
		}
		var missedCount int
		if err := e.db.SQL().QueryRowContext(ctx,
			`SELECT COUNT(*) FROM audit_log WHERE action = ? AND target = ?`,
			audit.ActionPublishMissed, op.ID,
		).Scan(&missedCount); err != nil {
			t.Fatalf("query audit_log: %v", err)
		}
		if missedCount != 1 {
			t.Errorf("audit_log publish.missed count = %d, want 1", missedCount)
		}

		foundMissedNotif := false
		for _, n := range e.notifier.Notifications() {
			if n.Kind == publish.NotificationKindOperationMissed && n.OpID == op.ID {
				foundMissedNotif = true
			}
		}
		if !foundMissedNotif {
			t.Errorf("expected operation_missed notification for %s", op.ID)
		}
	})
}

// TestFlow_ScheduledPublish_WithinGraceWindow_Publishes verifies that a job claimed
// within schedule_at + missed_grace_minutes still publishes normally.
func TestFlow_ScheduledPublish_WithinGraceWindow_Publishes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		ctx := context.Background()
		codec := newScheduledTestCodec()
		auditLog := audit.NewLog(e.db.DB, audit.WithClock(e.clk))
		sched := newTestSchedulerWithGrace(e, "worker_1", &codec, auditLog, 60*time.Minute)

		runAt := e.clk.Now().UTC().Add(1 * time.Hour)
		op, _ := schedulePost(t, e, sched, &codec, "within grace window", runAt)

		// Advance 59m past schedule_at (inside 60m grace).
		_ = e.clk.Sleep(ctx, 1*time.Hour+59*time.Minute)

		if _, err := sched.RunOnce(ctx); err != nil {
			t.Fatalf("RunOnce: %v", err)
		}

		got, err := e.db.Operations().Get(ctx, op.ID)
		if err != nil {
			t.Fatalf("Get op: %v", err)
		}
		if got.Phase != domain.PUBLISHED {
			t.Fatalf("phase = %s, want PUBLISHED (error=%s)", got.Phase, got.ErrorJSON)
		}
		if n := countCalls(e.mf.Inspect().Calls(), "threads_publish"); n != 1 {
			t.Errorf("threads_publish calls = %d, want 1", n)
		}
	})
}

// TestFlow_ScheduledPublish_Instagram_ExecutesAndMissedGuard verifies IG scheduled
// publish execution (with ScheduledGrant) and late-job MISSED guard (STORY-21-02 / FR-203).
func TestFlow_ScheduledPublish_Instagram_ExecutesAndMissedGuard(t *testing.T) {
	newIGSched := func(igEnv *igTestEnv, codec *confirm.StateCodec, auditLog *audit.Log, grace time.Duration) *jobs.Scheduler {
		cfg := jobs.DefaultConfig()
		cfg.OwnerID = "ig_worker_1"
		cfg.PollInterval = 30 * time.Second
		sched := jobs.New(igEnv.db, igEnv.clk, igEnv.idg, cfg)
		sched.Register(jobs.KindPublishScheduled, publish.NewScheduledHandler(publish.ScheduledDeps{
			DB:          igEnv.db,
			Exec:        igEnv.exec,
			Guard:       igEnv.guard,
			Accounts:    igEnv.accounts,
			Codec:       codec,
			Enqueuer:    sched,
			Notifier:    igEnv.notifier,
			AuditLog:    auditLog,
			MissedGrace: grace,
			Clock:       igEnv.clk,
		}))
		sched.Register(jobs.KindReconcile, publish.NewReconcileHandler(igEnv.rec))
		return sched
	}

	t.Run("on-time-ig-publish", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			igEnv := newIGTestEnv(t, igEnvOpts{})
			ctx := context.Background()
			codec := newScheduledTestCodec()
			auditLog := audit.NewLog(igEnv.db, audit.WithClock(igEnv.clk))
			sched := newIGSched(igEnv, &codec, auditLog, 60*time.Minute)

			intent := domain.IGPostIntent{
				IGKind:  domain.IGKindImage,
				Caption: "scheduled instagram image",
				Items: []domain.MediaRef{
					{Kind: domain.MediaKindImage, URL: "https://cdn.example.com/scheduled-ig.jpg"},
				},
			}
			_, approval := prepareAndApproveIG(t, igEnv, intent)
			runAt := igEnv.clk.Now().UTC().Add(2 * time.Hour)
			op, _, err := igEnv.opsSvc.Schedule(ctx, approval, runAt, &codec, sched)
			if err != nil {
				t.Fatalf("opsSvc.Schedule(ig): %v", err)
			}

			_ = igEnv.clk.Sleep(ctx, 2*time.Hour+time.Minute)
			if _, err := sched.RunOnce(ctx); err != nil {
				t.Fatalf("RunOnce: %v", err)
			}

			got, err := igEnv.db.Operations().Get(ctx, op.ID)
			if err != nil {
				t.Fatalf("Get op: %v", err)
			}
			if got.Phase != domain.PUBLISHED {
				t.Fatalf("IG scheduled phase = %s, want PUBLISHED (error=%s)", got.Phase, got.ErrorJSON)
			}
			if got.MediaID == "" {
				t.Errorf("expected non-empty MediaID on published IG scheduled op")
			}
		})
	})

	t.Run("missed-grace-ig-publish", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			igEnv := newIGTestEnv(t, igEnvOpts{})
			ctx := context.Background()
			codec := newScheduledTestCodec()
			auditLog := audit.NewLog(igEnv.db, audit.WithClock(igEnv.clk))
			sched := newIGSched(igEnv, &codec, auditLog, 30*time.Minute)

			intent := domain.IGPostIntent{
				IGKind:  domain.IGKindImage,
				Caption: "late instagram image",
				Items: []domain.MediaRef{
					{Kind: domain.MediaKindImage, URL: "https://cdn.example.com/late-ig.jpg"},
				},
			}
			_, approval := prepareAndApproveIG(t, igEnv, intent)
			runAt := igEnv.clk.Now().UTC().Add(1 * time.Hour)
			op, _, err := igEnv.opsSvc.Schedule(ctx, approval, runAt, &codec, sched)
			if err != nil {
				t.Fatalf("opsSvc.Schedule(ig): %v", err)
			}

			// Advance 31m past runAt (> 30m grace).
			callsBefore := len(igEnv.mf.Inspect().Calls())
			_ = igEnv.clk.Sleep(ctx, 1*time.Hour+31*time.Minute)
			if _, err := sched.RunOnce(ctx); err != nil {
				t.Fatalf("RunOnce: %v", err)
			}

			got, err := igEnv.db.Operations().Get(ctx, op.ID)
			if err != nil {
				t.Fatalf("Get op: %v", err)
			}
			if got.Phase != domain.MISSED {
				t.Fatalf("IG scheduled phase = %s, want MISSED (error=%s)", got.Phase, got.ErrorJSON)
			}
			if n := len(igEnv.mf.Inspect().Calls()) - callsBefore; n != 0 {
				t.Errorf("Meta HTTP calls during missed RunOnce = %d, want 0", n)
			}
			if _, _, err := audit.Verify(ctx, igEnv.db); err != nil {
				t.Fatalf("audit.Verify: %v", err)
			}
			var missedCount int
			if err := igEnv.db.SQL().QueryRowContext(ctx,
				`SELECT COUNT(*) FROM audit_log WHERE action = ? AND target = ?`,
				audit.ActionPublishMissed, op.ID,
			).Scan(&missedCount); err != nil {
				t.Fatalf("query audit_log: %v", err)
			}
			if missedCount != 1 {
				t.Errorf("audit_log publish.missed count = %d, want 1", missedCount)
			}
		})
	})
}

type fakePrecreateIGClient struct {
	instagram.Client
	createCalls  atomic.Int32
	statusCalls  atomic.Int32
	publishCalls atomic.Int32
}

func (f *fakePrecreateIGClient) CreateContainer(_ context.Context, _ instagram.ContainerSpec) (string, error) {
	n := f.createCalls.Add(1)
	return fmt.Sprintf("ig_precreate_c_%d", n), nil
}

func (f *fakePrecreateIGClient) ContainerStatus(_ context.Context, _ string) (instagram.ContainerStatus, string, error) {
	f.statusCalls.Add(1)
	return instagram.ContainerStatusFinished, "", nil
}

func (f *fakePrecreateIGClient) Publish(_ context.Context, _ string) (string, error) {
	n := f.publishCalls.Add(1)
	return fmt.Sprintf("ig_precreate_m_%d", n), nil
}

func (f *fakePrecreateIGClient) Permalink(_ context.Context, mediaID string) (string, error) {
	return "https://www.instagram.com/reel/" + mediaID + "/", nil
}

// TestFlow_ScheduledPublish_ThreePhasePrecreate_FixedClock verifies STORY-29-04 with a
// deterministic testkit.Clock:
//   - At T - 10m (PrecreateLead), an IG Reel transitions SCHEDULED -> CONTAINER_CREATED -> CONTAINER_READY
//     and reschedules Phase 2 publish for T without calling media_publish.
//   - At T, Phase 2 publishes promptly using the persisted container ID (1 CreateContainer, 1 Publish).
//   - At T + MissedGrace + 1m, a pre-created CONTAINER_READY op transitions cleanly to MISSED
//     without calling media_publish.
func TestFlow_ScheduledPublish_ThreePhasePrecreate_FixedClock(t *testing.T) {
	newPrecreateEnv := func(t *testing.T, grace, precreateLead time.Duration) (*igTestEnv, *testkit.Clock, *jobs.Scheduler, *confirm.StateCodec, *fakePrecreateIGClient) {
		t.Helper()
		clk := testkit.FixedClock(testkit.T0)
		igEnv := newIGTestEnv(t, igEnvOpts{clk: clk})
		fakeClient := &fakePrecreateIGClient{}
		igEnv.exec.WithInstagramClientFactory(func(context.Context, string) (instagram.Client, error) {
			return fakeClient, nil
		})
		codec := newScheduledTestCodec()
		auditLog := audit.NewLog(igEnv.db, audit.WithClock(clk))
		cfg := jobs.DefaultConfig()
		cfg.OwnerID = "ig_precreate_worker"
		cfg.PollInterval = 30 * time.Second
		sched := jobs.New(igEnv.db, clk, igEnv.idg, cfg)
		sched.Register(jobs.KindPublishScheduled, publish.NewScheduledHandler(publish.ScheduledDeps{
			DB:            igEnv.db,
			Exec:          igEnv.exec,
			Guard:         igEnv.guard,
			Accounts:      igEnv.accounts,
			Codec:         &codec,
			Enqueuer:      sched,
			Notifier:      igEnv.notifier,
			AuditLog:      auditLog,
			MissedGrace:   grace,
			PrecreateLead: precreateLead,
			Clock:         clk,
		}))
		sched.Register(jobs.KindReconcile, publish.NewReconcileHandler(igEnv.rec))
		return igEnv, clk, sched, &codec, fakeClient
	}

	schedulePrecreateReel := func(t *testing.T, igEnv *igTestEnv, sched *jobs.Scheduler, codec *confirm.StateCodec, runAt time.Time, lead time.Duration) domain.Operation {
		t.Helper()
		ctx := context.Background()
		intent := domain.IGPostIntent{
			IGKind:  domain.IGKindReel,
			Caption: "scheduled 3-phase reel",
			Items:   []domain.MediaRef{{Kind: domain.MediaKindVideo, URL: "https://cdn.example.com/reel.mp4"}},
		}
		_, approval := prepareAndApproveIG(t, igEnv, intent)
		op, jobID, err := igEnv.opsSvc.Schedule(ctx, approval, runAt, codec, sched)
		if err != nil {
			t.Fatalf("opsSvc.Schedule(ig reel): %v", err)
		}
		if !publish.NeedsPrecreate(op) {
			t.Fatalf("NeedsPrecreate(IGKindReel) = false, want true")
		}
		// Set job run_at to T - PrecreateLead (as Gate 8B scheduler wiring will enqueue).
		precreateAt := publish.PrecreateRunAt(op, runAt, lead)
		if _, err := igEnv.db.SQL().ExecContext(ctx,
			`UPDATE jobs SET run_at = ? WHERE id = ?`,
			precreateAt.UTC().Format("2006-01-02T15:04:05.000000000Z"), string(jobID),
		); err != nil {
			t.Fatalf("update job run_at for precreate: %v", err)
		}
		return op
	}

	t.Run("precreate_at_T_minus_10m_then_publish_at_T", func(t *testing.T) {
		ctx := context.Background()
		igEnv, clk, sched, codec, fakeClient := newPrecreateEnv(t, 30*time.Minute, 10*time.Minute)

		scheduleAt := clk.Now().UTC().Add(2 * time.Hour)
		op := schedulePrecreateReel(t, igEnv, sched, codec, scheduleAt, 10*time.Minute)

		// Advance to T - 10m: Phase 1 pre-creation must create & poll container -> CONTAINER_READY.
		clk.Advance(1*time.Hour + 50*time.Minute)
		if _, err := sched.RunOnce(ctx); err != nil {
			t.Fatalf("RunOnce at T-10m: %v", err)
		}

		mid, err := igEnv.db.Operations().Get(ctx, op.ID)
		if err != nil {
			t.Fatalf("Get op at T-10m: %v", err)
		}
		if mid.Phase != domain.CONTAINER_READY {
			t.Fatalf("phase at T-10m = %s, want CONTAINER_READY (error=%s)", mid.Phase, mid.ErrorJSON)
		}
		rec, err := publish.ParseContainerRecord(mid)
		if err != nil || rec.ContainerID == "" {
			t.Fatalf("expected persisted container_id at T-10m, got %+v (err=%v)", rec, err)
		}
		if got := fakeClient.createCalls.Load(); got != 1 {
			t.Errorf("CreateContainer calls at T-10m = %d, want 1", got)
		}
		if got := fakeClient.statusCalls.Load(); got != 1 {
			t.Errorf("ContainerStatus calls at T-10m = %d, want 1", got)
		}
		if got := fakeClient.publishCalls.Load(); got != 0 {
			t.Errorf("Publish calls at T-10m = %d, want 0 (must not publish early)", got)
		}

		// Advance to T - 1m: must still NOT publish.
		clk.Advance(9 * time.Minute)
		if _, err := sched.RunOnce(ctx); err != nil {
			t.Fatalf("RunOnce at T-1m: %v", err)
		}
		if got := fakeClient.publishCalls.Load(); got != 0 {
			t.Errorf("Publish calls at T-1m = %d, want 0", got)
		}

		// Advance to T: Phase 2 publishes promptly using the already-ready container ID.
		clk.Advance(1 * time.Minute)
		if _, err := sched.RunOnce(ctx); err != nil {
			t.Fatalf("RunOnce at T: %v", err)
		}

		finalOp, err := igEnv.db.Operations().Get(ctx, op.ID)
		if err != nil {
			t.Fatalf("Get op at T: %v", err)
		}
		if finalOp.Phase != domain.PUBLISHED {
			t.Fatalf("phase at T = %s, want PUBLISHED (error=%s)", finalOp.Phase, finalOp.ErrorJSON)
		}
		if finalOp.MediaID == "" {
			t.Errorf("expected non-empty MediaID at T")
		}
		if got := fakeClient.createCalls.Load(); got != 1 {
			t.Errorf("CreateContainer calls at T = %d, want 1 (must reuse pre-created container)", got)
		}
		if got := fakeClient.publishCalls.Load(); got != 1 {
			t.Errorf("Publish calls at T = %d, want 1", got)
		}
	})

	t.Run("precreated_missed_grace_at_T_plus_MissedGrace_plus_1m", func(t *testing.T) {
		ctx := context.Background()
		const grace = 30 * time.Minute
		igEnv, clk, sched, codec, fakeClient := newPrecreateEnv(t, grace, 10*time.Minute)

		scheduleAt := clk.Now().UTC().Add(2 * time.Hour)
		op := schedulePrecreateReel(t, igEnv, sched, codec, scheduleAt, 10*time.Minute)

		// Phase 1 at T - 10m -> CONTAINER_READY.
		clk.Advance(1*time.Hour + 50*time.Minute)
		if _, err := sched.RunOnce(ctx); err != nil {
			t.Fatalf("RunOnce at T-10m: %v", err)
		}
		mid, err := igEnv.db.Operations().Get(ctx, op.ID)
		if err != nil || mid.Phase != domain.CONTAINER_READY {
			t.Fatalf("phase at T-10m = %s (err=%v), want CONTAINER_READY", mid.Phase, err)
		}

		// Simulate daemon offline until T + MissedGrace + 1m (41m after T - 10m).
		clk.Advance(10*time.Minute + grace + time.Minute)
		if _, err := sched.RunOnce(ctx); err != nil {
			t.Fatalf("RunOnce at T+grace+1m: %v", err)
		}

		finalOp, err := igEnv.db.Operations().Get(ctx, op.ID)
		if err != nil {
			t.Fatalf("Get op at T+grace+1m: %v", err)
		}
		if finalOp.Phase != domain.MISSED {
			t.Fatalf("phase at T+grace+1m = %s, want MISSED (error=%s)", finalOp.Phase, finalOp.ErrorJSON)
		}
		if got := fakeClient.publishCalls.Load(); got != 0 {
			t.Errorf("Publish calls after missed grace = %d, want 0", got)
		}
		if _, _, err := audit.Verify(ctx, igEnv.db); err != nil {
			t.Fatalf("audit.Verify: %v", err)
		}
		var missedCount int
		if err := igEnv.db.SQL().QueryRowContext(ctx,
			`SELECT COUNT(*) FROM audit_log WHERE action = ? AND target = ?`,
			audit.ActionPublishMissed, op.ID,
		).Scan(&missedCount); err != nil {
			t.Fatalf("query audit_log: %v", err)
		}
		if missedCount != 1 {
			t.Errorf("audit_log publish.missed count = %d, want 1", missedCount)
		}
	})
}
