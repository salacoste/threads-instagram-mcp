package accounts_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/graph"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

func testKey(b byte) []byte {
	k := make([]byte, secrets.KEKSize)
	for i := range k {
		k[i] = b
	}
	return k
}

// offsetClock wraps clock.Real{} with a fixed offset so tests inside testing/synctest
// can run at an arbitrary target date (e.g. 2027-03-23) while keeping synctest's virtual timers.
type offsetClock struct {
	base   clock.Clock
	offset time.Duration
}

func newOffsetClock(targetStart time.Time) *offsetClock {
	base := clock.Real{}
	return &offsetClock{
		base:   base,
		offset: targetStart.UTC().Sub(base.Now().UTC()),
	}
}

func (c *offsetClock) Now() time.Time {
	return c.base.Now().Add(c.offset).UTC()
}

func (c *offsetClock) NewTimer(d time.Duration) clock.Timer {
	return c.base.NewTimer(d)
}

func (c *offsetClock) Sleep(ctx context.Context, d time.Duration) error {
	return c.base.Sleep(ctx, d)
}

func newThreadsAPI(mf *metafake.Fake, clk clock.Clock, pol *graph.RetryPolicy) *threads.Client {
	return threads.New(&graph.Client{
		Doer:   &http.Client{Transport: mf.RoundTripper()},
		Clock:  clk,
		Policy: pol,
	})
}

type testEnv struct {
	db     *testkit.DB
	clk    clock.Clock
	kek    secrets.KEKProvider
	env    *secrets.Envelope
	secReg *obs.SecretRegistry
	tokens *accounts.TokenStore
	reg    *accounts.Registry
	idg    *testkit.IDGen
}

func newTestEnv(t *testing.T, clk clock.Clock, opts ...accounts.RegistryOption) *testEnv {
	t.Helper()
	db := testkit.NewDB(t)
	return newTestEnvWithDB(t, db, clk, opts...)
}

func newTestEnvWithDB(t *testing.T, db *testkit.DB, clk clock.Clock, opts ...accounts.RegistryOption) *testEnv {
	t.Helper()
	if clk == nil {
		clk = testkit.FixedClock(testkit.T0)
	}
	kek := secrets.StaticKEK("", testKey(0x42))
	env := secrets.NewEnvelope(kek)
	secReg := obs.NewSecretRegistry()
	tokens := accounts.NewTokenStore(db.DB, env, clk, secReg)
	idg := testkit.SeqIDGen()
	reg := accounts.NewRegistry(db.DB, tokens, clk, idg, opts...)
	return &testEnv{
		db:     db,
		clk:    clk,
		kek:    kek,
		env:    env,
		secReg: secReg,
		tokens: tokens,
		reg:    reg,
		idg:    idg,
	}
}

func seedAccountAndToken(
	t *testing.T,
	te *testEnv,
	principalID, metaUserID, handle, tokVal, source string,
	issuedAt, expiresAt, grantExpiresAt time.Time,
	scopes []string,
) accounts.Account {
	t.Helper()
	ctx := context.Background()
	acct, err := te.reg.UpsertAccount(ctx, accounts.UpsertAccountParams{
		PrincipalID:    principalID,
		Platform:       accounts.PlatformThreads,
		MetaUserID:     metaUserID,
		Handle:         handle,
		AuthProfile:    accounts.AuthProfileThreadsOAuth,
		Status:         accounts.StatusActive,
		GrantExpiresAt: grantExpiresAt,
	})
	if err != nil {
		t.Fatalf("UpsertAccount(%s): %v", handle, err)
	}
	if err := te.tokens.Put(ctx, accounts.Token{
		AccountID:   acct.ID,
		Kind:        accounts.TokenKindLongLived,
		Value:       tokVal,
		ExpiresAt:   expiresAt,
		RefreshedAt: issuedAt,
		Scopes:      scopes,
		Source:      source,
	}); err != nil {
		t.Fatalf("TokenStore.Put(%s): %v", handle, err)
	}
	return acct
}
