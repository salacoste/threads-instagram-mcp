package publish_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

func newApprovedScheduler(e *testEnv, owner string, codec *confirm.StateCodec) *jobs.Scheduler {
	cfg := jobs.DefaultConfig()
	cfg.OwnerID = owner
	cfg.PollInterval = 1 * time.Second
	sched := jobs.New(e.db.DB, e.clk, e.idg, cfg)
	sched.Register(jobs.KindExecuteApproved, publish.NewApprovedHandler(publish.ApprovedDeps{
		DB:       e.db.DB,
		Ops:      e.opsSvc,
		Exec:     e.exec,
		Enqueuer: sched,
		Notifier: e.notifier,
		Codec:    codec,
		Clock:    e.clk,
	}))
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

func approveViaPage(t testing.TB, e *testEnv, sched *jobs.Scheduler, codec *confirm.StateCodec, op domain.Operation) {
	t.Helper()
	ctx := context.Background()
	reg := obs.NewSecretRegistry()
	issuer := confirm.NewLinkIssuer(e.db.DB, e.clk, "https://mcp.example.test", reg)
	rawToken, _, _, err := issuer.Issue(ctx, op)
	if err != nil {
		t.Fatalf("LinkIssuer.Issue: %v", err)
	}

	page := confirm.NewApprovalPage(confirm.PageDeps{
		Links:      issuer,
		Ops:        e.opsSvc,
		Jobs:       sched,
		Clock:      e.clk,
		CSRFKey:    bytes.Repeat([]byte{0x61}, 32),
		GrantCodec: codec,
		Sessions: confirm.SessionLookupFunc(func(*http.Request) (string, string, bool) {
			return op.PrincipalID, "sess_approved_test", true
		}),
	})

	// GET to obtain valid CSRF token.
	getReq := httptest.NewRequest(http.MethodGet, "/approve/"+rawToken, nil)
	getRec := httptest.NewRecorder()
	page.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("approval page GET status = %d, want 200", getRec.Code)
	}

	browser := testkit.NewBrowser(t)
	form := browser.Form(getRec.Result(), "#approval")
	form.Fields.Set("action", "approve")

	postReq := httptest.NewRequest(http.MethodPost, "/approve/"+rawToken, strings.NewReader(form.Fields.Encode()))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postRec := httptest.NewRecorder()
	page.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusOK {
		t.Fatalf("approval page POST approve status = %d, want 200 (body=%s)", postRec.Code, postRec.Body.String())
	}
}

func preparePostOp(t testing.TB, e *testEnv, text string) domain.Operation {
	t.Helper()
	ctx := context.Background()
	op, err := e.opsSvc.Prepare(ctx, ops.PrepareInput{
		Principal: testPrincipal,
		AccountID: e.acct.ID,
		Intent:    domain.PostIntent{Text: text},
		Preview:   text,
	})
	if err != nil {
		t.Fatalf("opsSvc.Prepare: %v", err)
	}
	if _, err := e.ledger.Reserve(ctx, e.acct.ID, domain.BucketPosts, op.ID); err != nil {
		t.Fatalf("ledger.Reserve: %v", err)
	}
	return op
}

// T-12-03-1
// FR-086 AC3
func TestFlow_ExecuteApproved_NoFault(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		codec := confirm.NewStateCodec(bytes.Repeat([]byte{0x5B}, 32))
		sched := newApprovedScheduler(e, "worker_1", &codec)

		op := preparePostOp(t, e, "hello from approval link")
		approveViaPage(t, e, sched, &codec, op)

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

		got, err := e.db.Operations().Get(context.Background(), op.ID)
		if err != nil {
			t.Fatalf("Get op: %v", err)
		}
		if got.Phase != domain.PUBLISHED {
			t.Fatalf("phase = %s, want PUBLISHED (error=%s)", got.Phase, got.ErrorJSON)
		}
		if got.ConfirmChannel != string(confirm.ChannelApprovalLink) {
			t.Errorf("ConfirmChannel = %q, want approval_link", got.ConfirmChannel)
		}
		if got.MediaID == "" || got.Permalink == "" {
			t.Errorf("expected media_id and permalink, got media_id=%q permalink=%q", got.MediaID, got.Permalink)
		}
		calls := e.mf.Inspect().Calls()
		if n := countCalls(calls, "threads_create"); n != 1 {
			t.Errorf("threads_create calls = %d, want 1", n)
		}
		if n := countCalls(calls, "threads_publish"); n != 1 {
			t.Errorf("threads_publish calls = %d, want 1", n)
		}
	})
}

// T-12-03-2
// FR-086 AC3
func TestFlow_ExecuteApproved_ScheduledAt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		codec := confirm.NewStateCodec(bytes.Repeat([]byte{0x5C}, 32))
		sched := newApprovedScheduler(e, "worker_1", &codec)

		op := preparePostOp(t, e, "scheduled after approval")
		runAt := e.clk.Now().UTC().Add(2 * time.Hour)

		// Approve via link issuer and enqueue execute_approved directly with op.ScheduledAt set,
		// verifying the execute_approved handler transitions APPROVED -> SCHEDULED and enqueues publish_scheduled.
		reg := obs.NewSecretRegistry()
		issuer := confirm.NewLinkIssuer(e.db.DB, e.clk, "https://mcp.example.test", reg)
		rawToken, _, _, err := issuer.Issue(context.Background(), op)
		if err != nil {
			t.Fatalf("Issue: %v", err)
		}
		approval, err := issuer.Consume(context.Background(), rawToken, op.PrincipalID, op)
		if err != nil {
			t.Fatalf("Consume: %v", err)
		}
		approvedOp, err := e.opsSvc.Approve(context.Background(), approval)
		if err != nil {
			t.Fatalf("Approve: %v", err)
		}
		// Persist future scheduled_at on the approved op.
		if _, err := e.db.SQL().ExecContext(context.Background(),
			`UPDATE operations SET scheduled_at = ? WHERE id = ?`,
			runAt.Format("2006-01-02T15:04:05.000000000Z"), approvedOp.ID,
		); err != nil {
			t.Fatalf("set scheduled_at: %v", err)
		}
		approvedOp.ScheduledAt = runAt

		grant, err := confirm.SealApproved(&codec, approval, approvedOp)
		if err != nil {
			t.Fatalf("SealApproved: %v", err)
		}
		payloadBytes, err := json.Marshal(publish.ApprovedJobPayload{OpID: approvedOp.ID, Grant: grant})
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		if _, err := sched.Enqueue(context.Background(), jobs.Job{
			Kind:        jobs.KindExecuteApproved,
			PayloadJSON: payloadBytes,
			DedupeKey:   confirm.ApprovedJobDedupeKey(approvedOp.ID),
		}, e.clk.Now().UTC()); err != nil {
			t.Fatalf("Enqueue execute_approved: %v", err)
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

		got, err := e.db.Operations().Get(context.Background(), approvedOp.ID)
		if err != nil {
			t.Fatalf("Get op: %v", err)
		}
		if got.Phase != domain.SCHEDULED {
			t.Fatalf("phase = %s, want SCHEDULED", got.Phase)
		}
		if n := countCalls(e.mf.Inspect().Calls(), "threads_create"); n != 0 {
			t.Fatalf("threads_create calls before schedule_at = %d, want 0", n)
		}

		var schedJobCount int
		if err := e.db.SQL().QueryRow(`SELECT COUNT(*) FROM jobs WHERE kind = ? AND state = 'pending'`, string(jobs.KindPublishScheduled)).Scan(&schedJobCount); err != nil {
			t.Fatalf("count publish_scheduled jobs: %v", err)
		}
		if schedJobCount != 1 {
			t.Fatalf("pending publish_scheduled job count = %d, want 1", schedJobCount)
		}
	})
}

// T-12-03-3
// FR-086 AC3
func TestFlow_ExecuteApproved_WorkerKilledAfterContainer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var statusCalls atomic.Int64
		hitContainerStatus := make(chan struct{})
		releaseStatus := make(chan struct{})

		e := newTestEnv(t, envOpts{
			rtWrap: func(next http.RoundTripper) http.RoundTripper {
				return roundTripFunc(func(req *http.Request) (*http.Response, error) {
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
		codec := confirm.NewStateCodec(bytes.Repeat([]byte{0x5D}, 32))
		schedA := newApprovedScheduler(e, "worker_a", &codec)

		op := preparePostOp(t, e, "survive kill after container")
		approveViaPage(t, e, schedA, &codec, op)

		ctxA, cancelA := context.WithCancel(context.Background())
		doneA := make(chan struct{})
		go func() {
			defer close(doneA)
			_ = schedA.Run(ctxA)
		}()

		<-hitContainerStatus
		cancelA()
		close(releaseStatus)
		<-doneA

		midOp, err := e.db.Operations().Get(context.Background(), op.ID)
		if err != nil {
			t.Fatalf("Get mid op: %v", err)
		}
		if midOp.Phase != domain.CONTAINER_CREATED {
			t.Fatalf("mid phase = %s, want CONTAINER_CREATED", midOp.Phase)
		}

		// Expire worker_a lease and start worker_b.
		_ = e.clk.Sleep(context.Background(), 3*time.Minute)
		schedB := newApprovedScheduler(e, "worker_b", &codec)
		ctxB, cancelB := context.WithCancel(context.Background())
		doneB := make(chan struct{})
		go func() {
			defer close(doneB)
			_ = schedB.Run(ctxB)
		}()

		_ = e.clk.Sleep(context.Background(), 5*time.Second)
		synctest.Wait()
		cancelB()
		<-doneB

		got, err := e.db.Operations().Get(context.Background(), op.ID)
		if err != nil {
			t.Fatalf("Get final op: %v", err)
		}
		if got.Phase != domain.PUBLISHED {
			t.Fatalf("final phase = %s, want PUBLISHED (error=%s)", got.Phase, got.ErrorJSON)
		}
		calls := e.mf.Inspect().Calls()
		if n := countCalls(calls, "threads_create"); n != 1 {
			t.Errorf("threads_create calls = %d, want 1 (must not duplicate container)", n)
		}
		if n := countCalls(calls, "threads_publish"); n != 1 {
			t.Errorf("threads_publish calls = %d, want 1", n)
		}
	})
}

// T-12-03-4
// FR-086 AC3
func TestFlow_ExecuteApproved_ContainerError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		e.mf.Faults().Add(metafake.Fault{
			Kind:     metafake.ContainerError,
			Endpoint: "threads_create",
			Times:    1,
			Message:  "bad media",
		})

		codec := confirm.NewStateCodec(bytes.Repeat([]byte{0x5E}, 32))
		sched := newApprovedScheduler(e, "worker_1", &codec)

		op := preparePostOp(t, e, "container error post")
		approveViaPage(t, e, sched, &codec, op)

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

		got, err := e.db.Operations().Get(context.Background(), op.ID)
		if err != nil {
			t.Fatalf("Get op: %v", err)
		}
		if got.Phase != domain.FAILED {
			t.Fatalf("phase = %s, want FAILED", got.Phase)
		}

		// Quota reservation must be released.
		var qState string
		if err := e.db.SQL().QueryRow(`SELECT state FROM quota_ledger WHERE op_id = ?`, op.ID).Scan(&qState); err != nil {
			t.Fatalf("query quota_ledger: %v", err)
		}
		if qState != "released" {
			t.Fatalf("quota state = %q, want released", qState)
		}

		// Notifier must have recorded operation_failed.
		foundFailed := false
		for _, n := range e.notifier.Notifications() {
			if n.Kind == publish.NotificationKindOperationFailed && n.OpID == op.ID {
				foundFailed = true
				break
			}
		}
		if !foundFailed {
			t.Fatalf("expected operation_failed notification for %s, got %+v", op.ID, e.notifier.Notifications())
		}
	})
}

// T-12-03-5
// FR-086 AC3
func TestFlow_ExecuteApproved_TamperedGrantFailsClosed(t *testing.T) {
	e := newTestEnv(t, envOpts{})
	codec := confirm.NewStateCodec(bytes.Repeat([]byte{0x5F}, 32))
	handler := publish.NewApprovedHandler(publish.ApprovedDeps{
		DB:       e.db.DB,
		Ops:      e.opsSvc,
		Exec:     e.exec,
		Notifier: e.notifier,
		GrantKey: func(context.Context) ([]byte, error) {
			return bytes.Repeat([]byte{0x5F}, 32), nil
		},
		Clock: e.clk,
	})

	op, approval := prepareAndApprove(t, e, domain.PostIntent{Text: "tampered"})
	grant, err := confirm.SealApproved(&codec, approval, op)
	if err != nil {
		t.Fatalf("SealApproved: %v", err)
	}
	payloadBytes, err := json.Marshal(publish.ApprovedJobPayload{
		OpID:  op.ID,
		Grant: confirm.ScheduledGrant(string(grant) + "tampered"),
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}

	res := handler(context.Background(), jobs.Record{
		ID:          "job_tampered",
		Kind:        jobs.KindExecuteApproved,
		PayloadJSON: payloadBytes,
	})
	if res.Outcome != jobs.OutcomeDone {
		t.Fatalf("outcome = %v, want Done", res.Outcome)
	}
	if n := len(e.mf.Inspect().Calls()); n != 0 {
		t.Fatalf("Meta calls = %d, want 0 on tampered grant", n)
	}

	got, err := e.db.Operations().Get(context.Background(), op.ID)
	if err != nil {
		t.Fatalf("Get op: %v", err)
	}
	if got.Phase != domain.FAILED {
		t.Fatalf("phase = %s, want FAILED", got.Phase)
	}
}
