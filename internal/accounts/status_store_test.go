package accounts_test

import (
	"context"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-03-06-7
// FR-015 AC2
func TestRegistry_ReauthStatusPersistsAcrossReopen(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	te := newTestEnv(t, clk)

	acct := seedAccountAndToken(
		t, te, "pr_1", "u_1", "alice", "TOK_REAUTH_1", accounts.TokenSourceOAuth,
		testkit.T0, testkit.T0.Add(60*24*time.Hour), testkit.T0.Add(90*24*time.Hour),
		[]string{accounts.ScopeThreadsBasic},
	)

	// Trigger sticky reauth_required via Use.
	err := te.reg.Use(ctx, "pr_1", acct.Ref(), func(_ context.Context, _ accounts.Token) error {
		return errs.New(errs.CodeReauthRequired, "token revoked")
	})
	if e, ok := errs.As(err); !ok || e.Code != errs.CodeReauthRequired {
		t.Fatalf("first Use err = %v, want reauth_required", err)
	}

	// Reopen a fresh Registry and TokenStore on the exact same DB.
	ts2 := accounts.NewTokenStore(te.db.DB, te.env, clk, obs.NewSecretRegistry())
	reg2 := accounts.NewRegistry(te.db.DB, ts2, clk, testkit.SeqIDGen())

	got, err := reg2.Get(ctx, "pr_1", acct.ID)
	if err != nil {
		t.Fatalf("reopened Registry.Get: %v", err)
	}
	if got.Status != accounts.StatusReauthRequired {
		t.Errorf("reopened status = %q, want %q", got.Status, accounts.StatusReauthRequired)
	}

	called := false
	err2 := reg2.Use(ctx, "pr_1", acct.Ref(), func(_ context.Context, _ accounts.Token) error {
		called = true
		return nil
	})
	if e, ok := errs.As(err2); !ok || e.Code != errs.CodeReauthRequired {
		t.Fatalf("reopened Use err = %v, want reauth_required", err2)
	}
	if called {
		t.Errorf("reopened Registry.Use called fn despite persisted reauth_required")
	}
}
