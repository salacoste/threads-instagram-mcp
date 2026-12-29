package publish_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

// T-07-04-1
// FR-042 AC2, FR-042 AC3
func TestFlow_PublishUnclear_Timeout(t *testing.T) {
	cases := []struct {
		name  string
		fault metafake.Fault
	}{
		{
			name:  "Timeout",
			fault: metafake.Fault{Kind: metafake.Timeout, Endpoint: "threads_publish", Times: 1},
		},
		{
			name:  "Status5xx",
			fault: metafake.Fault{Kind: metafake.Status5xx, Endpoint: "threads_publish", Times: 1},
		},
		{
			name:  "ConnReset",
			fault: metafake.Fault{Kind: metafake.DropAfterCommit, Endpoint: "threads_publish", Times: 1},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newTestEnv(t, envOpts{})
				e.mf.Faults().Add(tc.fault)

				_, approval := prepareAndApprove(t, e, domain.PostIntent{Text: "unclear " + tc.name})
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()

				op, err := e.exec.Execute(ctx, approval)
				if err != nil {
					t.Fatalf("Execute(%s): unexpected error %v", tc.name, err)
				}
				if op.Phase != domain.OUTCOME_UNKNOWN {
					t.Fatalf("phase = %s, want OUTCOME_UNKNOWN", op.Phase)
				}
				if op.ID == "" {
					t.Errorf("expected non-empty op_id")
				}
				oe, ok := publish.ParseOpError(op)
				if !ok {
					t.Fatalf("expected error_json hint on OUTCOME_UNKNOWN, got %q", op.ErrorJSON)
				}
				assertContains(t, strings.ToLower(oe.Hint), "do not retry")

				calls := e.mf.Inspect().Calls()
				if n := countCalls(calls, "threads_publish"); n != 1 {
					t.Errorf("Publish calls = %d, want 1", n)
				}
				if n := len(e.mf.Inspect().Containers(metafake.OneAccountID)); n != 1 {
					t.Errorf("Containers = %d, want 1", n)
				}

				// Quota must stay reserved while OUTCOME_UNKNOWN (I4).
				var state string
				if err := e.db.SQL().QueryRow(`SELECT state FROM quota_ledger WHERE op_id = ?`, op.ID).Scan(&state); err != nil {
					t.Fatalf("query quota_ledger: %v", err)
				}
				if state != "reserved" {
					t.Errorf("quota state = %q, want reserved", state)
				}
			})
		})
	}
}

// T-07-04-2
// FR-043 AC3, FR-043 AC4
func TestFlow_ReconcileOnePost_DropAfterCommit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		e.mf.Faults().Add(metafake.Fault{
			Kind:     metafake.DropAfterCommit,
			Endpoint: "threads_publish",
			Times:    1,
		})

		_, approval := prepareAndApprove(t, e, domain.PostIntent{Text: "drop after commit"})
		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if op.Phase != domain.OUTCOME_UNKNOWN {
			t.Fatalf("phase after execute = %s, want OUTCOME_UNKNOWN", op.Phase)
		}

		callsBeforeReconcile := len(e.mf.Inspect().Calls())
		reconciled, err := e.rec.ReconcileOne(context.Background(), op.ID)
		if err != nil {
			t.Fatalf("ReconcileOne: %v", err)
		}
		if reconciled.Phase != domain.PUBLISHED {
			t.Fatalf("reconciled phase = %s, want PUBLISHED", reconciled.Phase)
		}

		posts := e.mf.Inspect().Posts(metafake.OneAccountID)
		if len(posts) != 1 {
			t.Fatalf("inspect.Posts count = %d, want exactly 1 (F23)", len(posts))
		}
		if reconciled.MediaID != posts[0].ID {
			t.Errorf("reconciled.MediaID = %q, want %q", reconciled.MediaID, posts[0].ID)
		}

		calls := e.mf.Inspect().Calls()
		if n := countCalls(calls, "threads_publish"); n != 2 {
			t.Errorf("total Publish calls = %d, want 2 (same creation_id)", n)
		}
		if n := countCallsAfter(calls, callsBeforeReconcile, "threads_create"); n != 0 {
			t.Errorf("CreateContainer calls after OUTCOME_UNKNOWN = %d, want 0 (F23)", n)
		}

		var state string
		if err := e.db.SQL().QueryRow(`SELECT state FROM quota_ledger WHERE op_id = ?`, op.ID).Scan(&state); err != nil {
			t.Fatalf("query quota_ledger: %v", err)
		}
		if state != "committed" {
			t.Errorf("quota state after reconcile = %q, want committed", state)
		}
	})
}

// T-07-04-3
// FR-043 AC1, FR-043 AC3
func TestFlow_CrashBetweenPublishingAndReply_DropAfterCommit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e1 := newTestEnv(t, envOpts{})
		e1.mf.Faults().Add(metafake.Fault{
			Kind:     metafake.DropAfterCommit,
			Endpoint: "threads_publish",
			Times:    1,
		})

		// Prepare op1 and simulate crash right after Publish reached metafake with DropAfterCommit
		// by creating container, waiting for FINISHED, persisting PUBLISHING at T0, calling Publish directly
		// (which drops after commit), and discarding e1 without persisting OUTCOME_UNKNOWN.
		op1, _ := prepareAndApprove(t, e1, domain.PostIntent{Text: "crash mid-publish"})
		ctx := context.Background()
		cid, err := e1.api.CreateContainer(ctx, metafake.OneAccountToken, metafake.OneAccountID, publishContainerReq("crash mid-publish"))
		if err != nil {
			t.Fatalf("CreateContainer: %v", err)
		}
		time.Sleep(10 * time.Second)

		recJSON, _ := json.Marshal(publish.ContainerRecord{ContainerID: cid})
		if err := e1.db.Operations().Transition(ctx, op1.ID, domain.APPROVED, domain.CONTAINER_CREATED, store.OpPatch{ContainerIDsJSON: string(recJSON)}); err != nil {
			t.Fatalf("transition CONTAINER_CREATED: %v", err)
		}
		if err := e1.db.Operations().Transition(ctx, op1.ID, domain.CONTAINER_CREATED, domain.CONTAINER_READY, store.OpPatch{}); err != nil {
			t.Fatalf("transition CONTAINER_READY: %v", err)
		}
		if err := e1.db.Operations().Transition(ctx, op1.ID, domain.CONTAINER_READY, domain.PUBLISHING, store.OpPatch{}); err != nil {
			t.Fatalf("transition PUBLISHING: %v", err)
		}

		// Publish reaches metafake and commits post, then connection drops; process "crashes" leaving DB in PUBLISHING.
		_, pubErr := e1.api.Publish(ctx, metafake.OneAccountToken, metafake.OneAccountID, cid)
		if pubErr == nil {
			t.Fatalf("expected DropAfterCommit error from Publish")
		}
		if n := len(e1.mf.Inspect().Posts(metafake.OneAccountID)); n != 1 {
			t.Fatalf("expected metafake to have committed 1 post before drop, got %d", n)
		}

		// Advance 2m30s and insert a second recent op in PUBLISHING that must NOT be swept at T0+3m.
		time.Sleep(2*time.Minute + 30*time.Second)
		opRecent, _ := prepareAndApprove(t, e1, domain.PostIntent{Text: "recent publishing"})
		if err := e1.db.Operations().Transition(ctx, opRecent.ID, domain.APPROVED, domain.CONTAINER_CREATED, store.OpPatch{ContainerIDsJSON: string(recJSON)}); err != nil {
			t.Fatalf("recent CONTAINER_CREATED: %v", err)
		}
		if err := e1.db.Operations().Transition(ctx, opRecent.ID, domain.CONTAINER_CREATED, domain.CONTAINER_READY, store.OpPatch{}); err != nil {
			t.Fatalf("recent CONTAINER_READY: %v", err)
		}
		if err := e1.db.Operations().Transition(ctx, opRecent.ID, domain.CONTAINER_READY, domain.PUBLISHING, store.OpPatch{}); err != nil {
			t.Fatalf("recent PUBLISHING: %v", err)
		}

		// Advance 30s more (total 3m since op1 entered PUBLISHING, 30s since opRecent entered PUBLISHING).
		time.Sleep(30 * time.Second)
		callsBeforeStartup := len(e1.mf.Inspect().Calls())

		// Build a fresh Reconciler instance against the same DB and metafake.
		rec2 := publish.NewReconciler(publish.ReconcilerDeps{
			DB:       e1.db.DB,
			API:      e1.api,
			Accounts: e1.accounts,
			Quota:    e1.ledger,
			Guard:    e1.guard,
			Clock:    e1.clk,
			Notifier: e1.notifier,
		})
		if _, err := rec2.Startup(ctx); err != nil {
			t.Fatalf("rec2.Startup: %v", err)
		}

		got1, err := e1.db.Operations().Get(ctx, op1.ID)
		if err != nil {
			t.Fatalf("Get(op1): %v", err)
		}
		if got1.Phase != domain.PUBLISHED {
			t.Fatalf("op1 phase after Startup = %s, want PUBLISHED", got1.Phase)
		}
		if posts := e1.mf.Inspect().Posts(metafake.OneAccountID); len(posts) != 1 || got1.MediaID != posts[0].ID {
			t.Fatalf("Posts = %+v, op1.MediaID = %q, want 1 matching post", posts, got1.MediaID)
		}
		if n := countCallsAfter(e1.mf.Inspect().Calls(), callsBeforeStartup, "threads_create"); n != 0 {
			t.Errorf("CreateContainer calls during Startup = %d, want 0", n)
		}

		gotRecent, err := e1.db.Operations().Get(ctx, opRecent.ID)
		if err != nil {
			t.Fatalf("Get(opRecent): %v", err)
		}
		if gotRecent.Phase != domain.PUBLISHING {
			t.Errorf("opRecent phase = %s, want untouched PUBLISHING", gotRecent.Phase)
		}
	})
}

// T-07-04-4
// FR-043 AC2, FR-043 AC4
func TestFlow_ReconcileExpired_ContainerExpired(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		e.mf.Faults().Add(metafake.Fault{
			Kind:     metafake.Timeout,
			Endpoint: "threads_publish",
			Times:    1,
		})

		_, approval := prepareAndApprove(t, e, domain.PostIntent{Text: "expires before reconcile"})
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		op, err := e.exec.Execute(ctx, approval)
		if err != nil || op.Phase != domain.OUTCOME_UNKNOWN {
			t.Fatalf("Execute: phase=%s err=%v, want OUTCOME_UNKNOWN", op.Phase, err)
		}

		callsBeforeReconcile := len(e.mf.Inspect().Calls())
		e.mf.Clock().Advance(24 * time.Hour)

		reconciled, err := e.rec.ReconcileOne(context.Background(), op.ID)
		if err != nil {
			t.Fatalf("ReconcileOne: %v", err)
		}
		if reconciled.Phase != domain.FAILED {
			t.Fatalf("phase = %s, want FAILED", reconciled.Phase)
		}
		if n := countCallsAfter(e.mf.Inspect().Calls(), callsBeforeReconcile, "threads_create"); n != 0 {
			t.Errorf("CreateContainer calls after OUTCOME_UNKNOWN = %d, want 0", n)
		}
		usage, _ := e.ledger.Usage(context.Background(), e.acct.ID, domain.BucketPosts)
		if usage.Used != 0 {
			t.Errorf("posts usage after expired container = %d, want 0 (released)", usage.Used)
		}
	})
}

// T-07-04-5
// FR-043 AC2
func TestFlow_ReconcileExhausted_Timeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		e.mf.Faults().Add(metafake.Fault{
			Kind:     metafake.Timeout,
			Endpoint: "threads_publish",
			Times:    1,
		})

		_, approval := prepareAndApprove(t, e, domain.PostIntent{Text: "exhaust reconcile"})
		execCtx, execCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer execCancel()
		op, err := e.exec.Execute(execCtx, approval)
		if err != nil || op.Phase != domain.OUTCOME_UNKNOWN {
			t.Fatalf("Execute: phase=%s err=%v, want OUTCOME_UNKNOWN", op.Phase, err)
		}

		callsBeforeReconcile := len(e.mf.Inspect().Calls())
		e.mf.Faults().Add(metafake.Fault{
			Kind:     metafake.Timeout,
			Endpoint: "container_status",
			Times:    0, // infinite
		})

		runCtx, runCancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- e.rec.Run(runCtx)
		}()

		// Advance well past the full 6-attempt doubling backoff (30+60+120+240+480s + 6*10s + extra margin).
		time.Sleep(2 * time.Hour)
		runCancel()
		if runErr := <-done; runErr != nil && !errors.Is(runErr, context.Canceled) {
			t.Fatalf("Reconciler.Run exited with unexpected error: %v", runErr)
		}

		got, err := e.db.Operations().Get(context.Background(), op.ID)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if got.Phase != domain.OUTCOME_UNKNOWN {
			t.Fatalf("phase after exhaustion = %s, want OUTCOME_UNKNOWN", got.Phase)
		}
		if got.Attempts != publish.DefaultReconcileMaxAttempts {
			t.Errorf("attempts = %d, want %d", got.Attempts, publish.DefaultReconcileMaxAttempts)
		}

		statusAttempts := countCallsAfter(e.mf.Inspect().Calls(), callsBeforeReconcile, "container_status")
		if statusAttempts != publish.DefaultReconcileMaxAttempts {
			t.Errorf("container_status calls during reconcile = %d, want exactly %d", statusAttempts, publish.DefaultReconcileMaxAttempts)
		}
		if n := countCallsAfter(e.mf.Inspect().Calls(), callsBeforeReconcile, "threads_create"); n != 0 {
			t.Errorf("CreateContainer calls during reconcile = %d, want 0", n)
		}

		exhaustedNotifs := 0
		for _, n := range e.notifier.Notifications() {
			if n.Kind == publish.NotificationKindReconcileExhausted && n.OpID == op.ID {
				exhaustedNotifs++
			}
		}
		if exhaustedNotifs != 1 {
			t.Errorf("reconcile_exhausted notifications for %s = %d, want 1 (all: %+v)", op.ID, exhaustedNotifs, e.notifier.Notifications())
		}
	})
}

// T-07-04-6
// FR-043 AC2
func TestFlow_ReconcileContainerAlreadyPublished_Status5xx(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var droppedOnce atomic.Bool
		e := newTestEnv(t, envOpts{
			rtWrap: func(base http.RoundTripper) http.RoundTripper {
				return roundTripFunc(func(req *http.Request) (*http.Response, error) {
					resp, err := base.RoundTrip(req)
					// First threads_publish succeeds in metafake, then simulate a 502 Bad Gateway after commit.
					if err == nil && req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/threads_publish") && droppedOnce.CompareAndSwap(false, true) {
						_ = resp.Body.Close()
						return jsonHTTPResponse(req, http.StatusBadGateway, []byte(`{"error":{"message":"Bad Gateway","code":2}}`)), nil
					}
					return resp, err
				})
			},
		})

		_, approval := prepareAndApprove(t, e, domain.PostIntent{Text: "502 after commit"})
		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil || op.Phase != domain.OUTCOME_UNKNOWN {
			t.Fatalf("Execute: phase=%s err=%v, want OUTCOME_UNKNOWN", op.Phase, err)
		}

		callsBeforeReconcile := len(e.mf.Inspect().Calls())
		reconciled, err := e.rec.ReconcileOne(context.Background(), op.ID)
		if err != nil {
			t.Fatalf("ReconcileOne: %v", err)
		}
		if reconciled.Phase != domain.PUBLISHED {
			t.Fatalf("phase = %s, want PUBLISHED", reconciled.Phase)
		}
		posts := e.mf.Inspect().Posts(metafake.OneAccountID)
		if len(posts) != 1 || reconciled.MediaID != posts[0].ID {
			t.Fatalf("Posts = %+v, reconciled.MediaID = %q, want 1 post", posts, reconciled.MediaID)
		}
		if n := countCallsAfter(e.mf.Inspect().Calls(), callsBeforeReconcile, "threads_create"); n != 0 {
			t.Errorf("CreateContainer calls after OUTCOME_UNKNOWN = %d, want 0", n)
		}
	})
}

// T-07-04-7
// FR-043 AC1
func TestReconciler_StartupSelectsOnlyStuck(t *testing.T) {
	clk := testkit.FixedClock(testkit.T0)
	e := newTestEnv(t, envOpts{clk: clk})
	ctx := context.Background()

	// Verify handled phases table and FSM outgoing edges (AC8).
	handled := publish.ReconcilerHandledPhases()
	if len(handled) != 2 || handled[0] != domain.PUBLISHING || handled[1] != domain.OUTCOME_UNKNOWN {
		t.Fatalf("ReconcilerHandledPhases() = %v, want [PUBLISHING OUTCOME_UNKNOWN]", handled)
	}
	for _, p := range handled {
		hasEdge := false
		for _, to := range domain.AllPhases() {
			if domain.CanTransition(p, to) {
				hasEdge = true
				break
			}
		}
		if !hasEdge {
			t.Errorf("handled phase %s has no outgoing FSM edge", p)
		}
	}

	// Create a real finished container in metafake for the stuck PUBLISHING & OUTCOME_UNKNOWN ops.
	cidStuck, err := e.api.CreateContainer(ctx, metafake.OneAccountToken, metafake.OneAccountID, publishContainerReq("stuck"))
	if err != nil {
		t.Fatalf("CreateContainer stuck: %v", err)
	}
	cidUnknown, err := e.api.CreateContainer(ctx, metafake.OneAccountToken, metafake.OneAccountID, publishContainerReq("unknown"))
	if err != nil {
		t.Fatalf("CreateContainer unknown: %v", err)
	}
	e.mf.Clock().Advance(15 * time.Second)

	// Insert one operation in each of the 11 phases at T0, plus one recent PUBLISHING op at T0+2m30s.
	byPhase := make(map[domain.Phase]string)
	for _, p := range domain.AllPhases() {
		intent := domain.PostIntent{Text: "op in " + string(p)}
		raw, _ := json.Marshal(intent)
		digest, _ := domain.PayloadDigest(intent)
		id := "op_phase_" + strings.ToLower(string(p))
		containerJSON := ""
		if p == domain.PUBLISHING {
			b, _ := json.Marshal(publish.ContainerRecord{ContainerID: cidStuck})
			containerJSON = string(b)
		}
		if p == domain.OUTCOME_UNKNOWN {
			b, _ := json.Marshal(publish.ContainerRecord{ContainerID: cidUnknown})
			containerJSON = string(b)
		}
		op := domain.Operation{
			ID:               id,
			PrincipalID:      testPrincipal,
			AccountID:        e.acct.ID,
			Kind:             string(domain.KindPost),
			Phase:            p,
			Version:          1,
			IntentJSON:       string(raw),
			PayloadDigest:    digest,
			ContainerIDsJSON: containerJSON,
			CreatedAt:        testkit.T0,
			UpdatedAt:        testkit.T0,
		}
		if err := e.db.Operations().Insert(ctx, op); err != nil {
			t.Fatalf("Insert(%s): %v", p, err)
		}
		byPhase[p] = id
	}

	// Recent PUBLISHING op updated at T0+2m30s (within 2m publish_timeout at T0+3m).
	recentIntent := domain.PostIntent{Text: "recent publishing"}
	recentRaw, _ := json.Marshal(recentIntent)
	recentDigest, _ := domain.PayloadDigest(recentIntent)
	recentID := "op_publishing_recent"
	if err := e.db.Operations().Insert(ctx, domain.Operation{
		ID:            recentID,
		PrincipalID:   testPrincipal,
		AccountID:     e.acct.ID,
		Kind:          string(domain.KindPost),
		Phase:         domain.PUBLISHING,
		Version:       1,
		IntentJSON:    string(recentRaw),
		PayloadDigest: recentDigest,
		CreatedAt:     testkit.T0.Add(2*time.Minute + 30*time.Second),
		UpdatedAt:     testkit.T0.Add(2*time.Minute + 30*time.Second),
	}); err != nil {
		t.Fatalf("Insert recent: %v", err)
	}

	clk.Advance(3 * time.Minute)
	if _, err := e.rec.Startup(ctx); err != nil {
		t.Fatalf("Startup: %v", err)
	}

	for _, p := range domain.AllPhases() {
		got, err := e.db.Operations().Get(ctx, byPhase[p])
		if err != nil {
			t.Fatalf("Get(%s): %v", p, err)
		}
		if p == domain.PUBLISHING || p == domain.OUTCOME_UNKNOWN {
			if got.Phase != domain.PUBLISHED {
				t.Errorf("phase %s after Startup = %s, want PUBLISHED", p, got.Phase)
			}
		} else if got.Phase != p || got.Version != 1 {
			t.Errorf("phase %s was unexpectedly mutated: phase=%s version=%d", p, got.Phase, got.Version)
		}
	}

	gotRecent, err := e.db.Operations().Get(ctx, recentID)
	if err != nil {
		t.Fatalf("Get(recent): %v", err)
	}
	if gotRecent.Phase != domain.PUBLISHING || gotRecent.Version != 1 {
		t.Errorf("recent PUBLISHING op was mutated: phase=%s version=%d", gotRecent.Phase, gotRecent.Version)
	}
}

// STORY-24-02: Silent-publish probe for IG media_publish subcodes 2207051 and 2207032.
func TestFlow_IGMediaPublish_SilentPublish2207051And2207032_ReconcilesWithoutDuplicate(t *testing.T) {
	for _, subcode := range []int{2207051, 2207032} {
		t.Run("subcode_"+strings.TrimSpace(time.Duration(subcode).String()), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var publishCalls atomic.Int32
				var body []byte
				if subcode == 2207051 {
					body = []byte(`{"error":{"message":"Silent publish error","type":"OAuthException","code":9007,"error_subcode":2207051,"fbtrace_id":"T_2207051"}}`)
				} else {
					body = []byte(`{"error":{"message":"Transient publish error","type":"OAuthException","code":9007,"error_subcode":2207032,"fbtrace_id":"T_2207032"}}`)
				}

				e := newIGTestEnv(t, igEnvOpts{
					rtWrap: func(base http.RoundTripper) http.RoundTripper {
						return roundTripFunc(func(req *http.Request) (*http.Response, error) {
							if req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/media_publish") {
								publishCalls.Add(1)
								// Let metafake commit the post so ContainerStatus=PUBLISHED and ListMedia has it,
								// then return the Meta silent-publish error subcode to the caller.
								resp, err := base.RoundTrip(req)
								if err == nil && resp != nil {
									_ = resp.Body.Close()
								}
								return jsonHTTPResponse(req, http.StatusBadRequest, body), nil
							}
							return base.RoundTrip(req)
						})
					},
				})

				_, approval := prepareAndApproveIG(t, e, domain.IGPostIntent{
					IGKind:  domain.IGKindImage,
					Caption: "silent publish test",
					Items:   []domain.MediaRef{{URL: "https://media.example.invalid/pic.jpg", Kind: domain.MediaKindImage}},
				})

				op, err := e.exec.Execute(context.Background(), approval)
				if err != nil {
					t.Fatalf("Execute: unexpected error %v", err)
				}
				if op.Phase != domain.OUTCOME_UNKNOWN {
					t.Fatalf("phase after execute = %s, want OUTCOME_UNKNOWN", op.Phase)
				}
				if got := publishCalls.Load(); got != 1 {
					t.Fatalf("media_publish calls after execute = %d, want 1 (never retried)", got)
				}

				reconciled, err := e.rec.ReconcileOne(context.Background(), op.ID)
				if err != nil {
					t.Fatalf("ReconcileOne: %v", err)
				}
				if reconciled.Phase != domain.PUBLISHED {
					t.Fatalf("reconciled phase = %s, want PUBLISHED", reconciled.Phase)
				}
				if reconciled.MediaID == "" {
					t.Errorf("expected non-empty reconciled MediaID")
				}
				if got := publishCalls.Load(); got != 1 {
					t.Errorf("total media_publish calls = %d, want 1 (zero duplicate publish)", got)
				}
			})
		})
	}
}

// STORY-24-02: IG container-create 2207032 retry + post-publish permalink 500 fallback.
func TestFlow_IGContainerCreate_2207032_AndPermalinkFallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var createCalls atomic.Int32
		body2207032 := []byte(`{"error":{"message":"Transient container error","type":"OAuthException","code":9007,"error_subcode":2207032,"fbtrace_id":"T_IG_2207032"}}`)

		e := newIGTestEnv(t, igEnvOpts{
			rtWrap: func(base http.RoundTripper) http.RoundTripper {
				return roundTripFunc(func(req *http.Request) (*http.Response, error) {
					if req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/media") {
						if createCalls.Add(1) <= 2 {
							return jsonHTTPResponse(req, http.StatusBadRequest, body2207032), nil
						}
					}
					if req.Method == http.MethodGet && strings.Contains(req.URL.Query().Get("fields"), "permalink") {
						return jsonHTTPResponse(req, http.StatusInternalServerError, []byte(`{"error":{"message":"Internal error","code":2}}`)), nil
					}
					return base.RoundTrip(req)
				})
			},
		})

		_, approval := prepareAndApproveIG(t, e, domain.IGPostIntent{
			IGKind:  domain.IGKindImage,
			Caption: "ig retry and permalink fallback",
			Items:   []domain.MediaRef{{URL: "https://media.example.invalid/ig.jpg", Kind: domain.MediaKindImage}},
		})

		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if op.Phase != domain.PUBLISHED {
			t.Fatalf("phase = %s, want PUBLISHED", op.Phase)
		}
		if op.MediaID == "" {
			t.Errorf("expected non-empty MediaID")
		}
		if op.Permalink != "" {
			t.Errorf("Permalink = %q, want empty on permalink 500 fallback", op.Permalink)
		}
		if got := createCalls.Load(); got != 3 {
			t.Errorf("IG container create calls = %d, want 3", got)
		}
	})
}
