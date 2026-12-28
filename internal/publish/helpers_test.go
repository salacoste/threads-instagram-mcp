package publish_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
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

const testPrincipal = "pr_test"

var allTestScopes = []string{
	accounts.ScopeThreadsBasic,
	accounts.ScopeThreadsContentPublish,
	accounts.ScopeThreadsReadReplies,
	accounts.ScopeThreadsKeywordSearch,
	accounts.ScopeThreadsManageMentions,
	accounts.ScopeThreadsManageReplies,
	accounts.ScopeThreadsManageInsights,
	accounts.ScopeThreadsDelete,
	"threads_location_tagging",
}

type quotaReleaserAdapter struct {
	ledger *quota.Ledger
}

func (a quotaReleaserAdapter) Release(ctx context.Context, opID string) error {
	return a.ledger.ApplyPhase(ctx, opID, domain.CANCELLED)
}

type testEnv struct {
	t        testing.TB
	db       *testkit.DB
	clk      clock.Clock
	mf       *metafake.Fake
	api      *threads.Client
	idg      *testkit.IDGen
	tokens   *accounts.TokenStore
	accounts *accounts.Registry
	acct     accounts.Account
	codes    *confirm.Codes
	ledger   *quota.Ledger
	guard    *quota.Guard
	opsSvc   *ops.Service
	notifier *testkit.RecordingNotifier
	exec     *publish.Executor
	rec      *publish.Reconciler
}

type envOpts struct {
	seed       string
	clk        clock.Clock
	db         *testkit.DB
	mf         *metafake.Fake
	scopes     []string
	rtWrap     func(http.RoundTripper) http.RoundTripper
	media      publish.MediaResolver
	pollBudget time.Duration
}

func newTestEnv(t testing.TB, opts envOpts) *testEnv {
	t.Helper()
	clk := opts.clk
	if clk == nil {
		clk = clock.Real{}
	}
	db := opts.db
	if db == nil {
		db = testkit.NewDB(t, store.WithClock(clk))
	}
	mf := opts.mf
	if mf == nil {
		mf = metafake.New(t)
		seed := opts.seed
		if seed == "" {
			seed = "one-account"
		}
		mf.Seed(seed)
	}

	rt := mf.RoundTripper()
	if opts.rtWrap != nil {
		rt = opts.rtWrap(rt)
	}
	api := threads.New(&graph.Client{
		Doer:  &http.Client{Transport: rt},
		Clock: clk,
	})

	idg := testkit.SeqIDGen()
	key := make([]byte, secrets.KEKSize)
	for i := range key {
		key[i] = 0x5A
	}
	kek := secrets.StaticKEK("", key)
	env := secrets.NewEnvelope(kek)
	secReg := obs.NewSecretRegistry()
	tokenStore := accounts.NewTokenStore(db.DB, env, clk, secReg)
	acctReg := accounts.NewRegistry(db.DB, tokenStore, clk, idg)

	scopes := opts.scopes
	if scopes == nil {
		scopes = allTestScopes
	}
	now := clk.Now().UTC()
	ctx := context.Background()
	acct, err := acctReg.UpsertAccount(ctx, accounts.UpsertAccountParams{
		PrincipalID:    testPrincipal,
		Platform:       accounts.PlatformThreads,
		MetaUserID:     metafake.OneAccountID,
		Handle:         metafake.OneAccountHandle,
		AuthProfile:    accounts.AuthProfileThreadsOAuth,
		Status:         accounts.StatusActive,
		GrantExpiresAt: now.Add(90 * 24 * time.Hour),
	})
	if err != nil {
		t.Fatalf("UpsertAccount: %v", err)
	}
	if err := tokenStore.Put(ctx, accounts.Token{
		AccountID:   acct.ID,
		Kind:        accounts.TokenKindLongLived,
		Value:       metafake.OneAccountToken,
		ExpiresAt:   now.Add(60 * 24 * time.Hour),
		RefreshedAt: now,
		Scopes:      scopes,
		Source:      accounts.TokenSourceOAuth,
	}); err != nil {
		t.Fatalf("TokenStore.Put: %v", err)
	}

	notifier := &testkit.RecordingNotifier{}
	codes := confirm.NewCodes(db.DB, clk, key, secReg)
	ledger := quota.NewLedger(db.DB, clk, idg, nil)
	guard := quota.NewGuard(db.DB, ledger, nil, clk, quota.GuardConfig{})
	opsSvc := ops.New(db.DB, clk, idg, quotaReleaserAdapter{ledger: ledger},
		ops.WithNotifier(notifier),
		ops.WithCodes(codes),
	)

	exec := publish.NewExecutor(publish.ExecutorDeps{
		DB:         db.DB,
		API:        api,
		Accounts:   acctReg,
		Quota:      ledger,
		Guard:      guard,
		Media:      opts.media,
		Clock:      clk,
		Notifier:   notifier,
		PollBudget: opts.pollBudget,
	})
	rec := publish.NewReconciler(publish.ReconcilerDeps{
		DB:       db.DB,
		API:      api,
		Accounts: acctReg,
		Quota:    ledger,
		Guard:    guard,
		Media:    opts.media,
		Clock:    clk,
		Notifier: notifier,
	})

	return &testEnv{
		t:        t,
		db:       db,
		clk:      clk,
		mf:       mf,
		api:      api,
		idg:      idg,
		tokens:   tokenStore,
		accounts: acctReg,
		acct:     acct,
		codes:    codes,
		ledger:   ledger,
		guard:    guard,
		opsSvc:   opsSvc,
		notifier: notifier,
		exec:     exec,
		rec:      rec,
	}
}

// prepareAndApprove prepares an op, reserves its quota bucket(s), obtains a genuine
// confirm.Approval via testkit.ApproveViaToolCode, and transitions it to APPROVED.
func prepareAndApprove(t testing.TB, e *testEnv, intent domain.Intent) (domain.Operation, confirm.Approval) {
	t.Helper()
	ctx := context.Background()
	op, err := e.opsSvc.Prepare(ctx, ops.PrepareInput{
		Principal: testPrincipal,
		AccountID: e.acct.ID,
		Intent:    intent,
		Preview:   "preview " + string(intent.Kind()),
	})
	if err != nil {
		t.Fatalf("ops.Prepare(%s): %v", intent.Kind(), err)
	}

	kind := intent.Kind()
	if chain, ok := intent.(domain.ChainIntent); ok {
		for i := range chain.Links {
			if _, err := e.ledger.Reserve(ctx, e.acct.ID, domain.BucketPosts, publish.ChainLinkQuotaOpID(op.ID, i)); err != nil {
				t.Fatalf("ledger.Reserve chain link %d: %v", i, err)
			}
		}
	} else if bucket, hasBucket := publish.BucketForKind(kind); hasBucket {
		if _, err := e.ledger.Reserve(ctx, e.acct.ID, bucket, op.ID); err != nil {
			t.Fatalf("ledger.Reserve(%s): %v", bucket, err)
		}
	}

	approval := testkit.ApproveViaToolCode(t, e.codes, op)
	approved, err := e.opsSvc.Approve(ctx, approval)
	if err != nil {
		t.Fatalf("ops.Approve(%s): %v", op.ID, err)
	}
	return approved, approval
}

func countCalls(calls []metafake.Call, endpoint string) int {
	n := 0
	for _, c := range calls {
		if c.Endpoint == endpoint {
			n++
		}
	}
	return n
}

func countCallsAfter(calls []metafake.Call, startIdx int, endpoint string) int {
	if startIdx < 0 {
		startIdx = 0
	}
	if startIdx >= len(calls) {
		return 0
	}
	return countCalls(calls[startIdx:], endpoint)
}

func readThreadFixture(t testing.TB, name string) (int, []byte) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "fixtures", "threads", name+".json"))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	var env struct {
		Status int             `json:"_status"`
		Body   json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("parse fixture %s: %v", name, err)
	}
	return env.Status, env.Body
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jsonHTTPResponse(req *http.Request, status int, body []byte) *http.Response {
	return &http.Response{
		StatusCode:    status,
		Status:        http.StatusText(status),
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        http.Header{"Content-Type": {"application/json"}},
		Body:          io.NopCloser(bytes.NewReader(body)),
		ContentLength: int64(len(body)),
		Request:       req,
	}
}

func assertContains(t testing.TB, got, substr string) {
	t.Helper()
	if !strings.Contains(got, substr) {
		t.Errorf("got %q, want substring %q", got, substr)
	}
}
