package jobs_test

import (
	"bytes"
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/graph"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

type quotaReleaser struct {
	ledger *quota.Ledger
}

func (r quotaReleaser) Release(ctx context.Context, opID string) error {
	return r.ledger.ApplyPhase(ctx, opID, domain.CANCELLED)
}

// T-18-03-4
// FR-121 AC1
// NFR-SAFE-2
func TestFlow_TwoInstances_ScheduledPublish_DropAfterCommit(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	ids := testkit.SeqIDGen()

	mf := metafake.New(t)
	mf.Seed("one-account")
	mf.Faults().Add(metafake.Fault{
		Kind:     metafake.DropAfterCommit,
		Endpoint: "threads_publish",
		Times:    1,
	})

	kek := secrets.StaticKEK("", bytes.Repeat([]byte{0x5A}, secrets.KEKSize))
	env := secrets.NewEnvelope(kek)
	secReg := obs.NewSecretRegistry()
	toks := accounts.NewTokenStore(db.DB, env, clk, secReg)
	acctReg := accounts.NewRegistry(db.DB, toks, clk, ids)

	const principalID = "pr_multi_1"
	acct, err := acctReg.UpsertAccount(ctx, accounts.UpsertAccountParams{
		PrincipalID:    principalID,
		Platform:       accounts.PlatformThreads,
		MetaUserID:     metafake.OneAccountID,
		Handle:         metafake.OneAccountHandle,
		AuthProfile:    accounts.AuthProfileThreadsOAuth,
		Status:         accounts.StatusActive,
		GrantExpiresAt: testkit.T0.Add(90 * 24 * time.Hour),
	})
	if err != nil {
		t.Fatalf("UpsertAccount: %v", err)
	}
	if err := toks.Put(ctx, accounts.Token{
		AccountID:   acct.ID,
		Kind:        accounts.TokenKindLongLived,
		Value:       metafake.OneAccountToken,
		ExpiresAt:   testkit.T0.Add(60 * 24 * time.Hour),
		RefreshedAt: testkit.T0,
		Scopes: []string{
			accounts.ScopeThreadsBasic,
			accounts.ScopeThreadsContentPublish,
			accounts.ScopeThreadsReadReplies,
		},
		Source: accounts.TokenSourceOAuth,
	}); err != nil {
		t.Fatalf("toks.Put: %v", err)
	}

	hmacKey := bytes.Repeat([]byte{0x77}, 32)
	codec := confirm.NewStateCodec(hmacKey)
	codes := confirm.NewCodes(db.DB, clk, bytes.Repeat([]byte{0x88}, 32), secReg)
	ledger := quota.NewLedger(db.DB, clk, ids, nil)
	opsSvc := ops.New(db.DB, clk, ids, quotaReleaser{ledger: ledger}, ops.WithCodes(codes))

	type instance struct {
		sched *jobs.Scheduler
		rec   *publish.Reconciler
	}
	newInstance := func(owner string) instance {
		api := threads.New(&graph.Client{
			Doer:  &http.Client{Transport: mf.RoundTripper()},
			Clock: clk,
		})
		instLedger := quota.NewLedger(db.DB, clk, ids, nil)
		guard := quota.NewGuard(db.DB, instLedger, nil, clk, quota.GuardConfig{})
		exec := publish.NewExecutor(publish.ExecutorDeps{
			DB:       db.DB,
			API:      api,
			Accounts: acctReg,
			Quota:    instLedger,
			Guard:    guard,
			Clock:    clk,
		})
		rec := publish.NewReconciler(publish.ReconcilerDeps{
			DB:       db.DB,
			API:      api,
			Accounts: acctReg,
			Quota:    instLedger,
			Guard:    guard,
			Clock:    clk,
		})
		cfg := jobs.DefaultConfig()
		cfg.OwnerID = owner
		sched := jobs.New(db.DB, clk, ids, cfg)
		sched.Register(jobs.KindPublishScheduled, publish.NewScheduledHandler(publish.ScheduledDeps{
			DB:       db.DB,
			Exec:     exec,
			Guard:    guard,
			Accounts: acctReg,
			Codec:    &codec,
			Enqueuer: sched,
			Clock:    clk,
		}))
		sched.Register(jobs.KindReconcile, publish.NewReconcileHandler(rec))
		return instance{sched: sched, rec: rec}
	}

	instA := newInstance("inst-a")
	instB := newInstance("inst-b")

	// Prepare, approve, and schedule one Threads post for T0+5m.
	intent := domain.PostIntent{Text: "multi-instance drop-after-commit post"}
	prep, err := opsSvc.Prepare(ctx, ops.PrepareInput{
		Principal: principalID,
		AccountID: acct.ID,
		Intent:    intent,
		Preview:   "preview",
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	approval := testkit.ApproveViaToolCode(t, codes, prep)
	if _, err := opsSvc.Approve(ctx, approval); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	runAt := testkit.T0.Add(5 * time.Minute)
	schedOp, _, err := opsSvc.Schedule(ctx, approval, runAt, &codec, instA.sched)
	if err != nil {
		t.Fatalf("Schedule: %v", err)
	}

	// Advance past runAt (keeping metafake's virtual clock aligned with clk) and race both instances.
	clk.Advance(6 * time.Minute)
	mf.Clock().Advance(6 * time.Minute)

	runBoth := func() {
		start := make(chan struct{})
		errCh := make(chan error, 2)
		var wg sync.WaitGroup
		for _, inst := range []instance{instA, instB} {
			wg.Add(1)
			go func(in instance) {
				defer wg.Done()
				<-start
				if _, err := in.sched.RunOnce(ctx); err != nil {
					errCh <- err
				}
			}(inst)
		}
		stopTick := make(chan struct{})
		tickDone := make(chan struct{})
		go func() {
			defer close(tickDone)
			tk := time.NewTicker(5 * time.Millisecond)
			defer tk.Stop()
			for {
				select {
				case <-stopTick:
					return
				case <-tk.C:
					clk.Advance(time.Second)
					mf.Clock().Advance(time.Second)
				}
			}
		}()
		close(start)
		wg.Wait()
		close(stopTick)
		<-tickDone
		close(errCh)
		for err := range errCh {
			t.Fatalf("concurrent RunOnce: %v", err)
		}
	}

	// Pass 1: scheduled publish hits DropAfterCommit -> OUTCOME_UNKNOWN + enqueues reconcile.
	runBoth()
	// Pass 2: advance clock slightly and run both schedulers + startup reconcilers concurrently.
	clk.Advance(30 * time.Second)
	mf.Clock().Advance(30 * time.Second)
	runBoth()
	if _, err := instA.rec.Startup(ctx); err != nil {
		t.Fatalf("instA.rec.Startup: %v", err)
	}
	if _, err := instB.rec.Startup(ctx); err != nil {
		t.Fatalf("instB.rec.Startup: %v", err)
	}

	posts := mf.Inspect().Posts(metafake.OneAccountID)
	if len(posts) != 1 {
		t.Fatalf("metafake posts count = %d, want 1 (posts=%+v)", len(posts), posts)
	}
	if posts[0].Text != intent.Text {
		t.Errorf("post text = %q, want %q", posts[0].Text, intent.Text)
	}

	gotOp, err := db.Operations().Get(ctx, schedOp.ID)
	if err != nil {
		t.Fatalf("Get(%s): %v", schedOp.ID, err)
	}
	if gotOp.Phase != domain.PUBLISHED {
		t.Fatalf("operation phase = %s, want PUBLISHED (error=%s)", gotOp.Phase, gotOp.ErrorJSON)
	}
	if gotOp.MediaID != posts[0].ID {
		t.Errorf("operation media_id = %q, want %q", gotOp.MediaID, posts[0].ID)
	}
}
