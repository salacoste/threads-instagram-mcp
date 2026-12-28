package accounts_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

// T-03-06-6
// FR-015 AC2
func TestFlow_RegistryUse_TokenExpired(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	mf := metafake.New(t)
	mf.Seed("one-account")
	mf.Faults().Add(metafake.Fault{
		Kind:     metafake.TokenExpired,
		Endpoint: "me",
		Times:    1,
	})
	te := newTestEnv(t, clk)
	api := newThreadsAPI(mf, clk, nil)

	acct := seedAccountAndToken(
		t, te, "pr_1", metafake.OneAccountID, metafake.OneAccountHandle,
		metafake.OneAccountToken, accounts.TokenSourceOAuth,
		testkit.T0, testkit.T0.Add(60*24*time.Hour), testkit.T0.Add(90*24*time.Hour),
		[]string{accounts.ScopeThreadsBasic},
	)

	// First Use hits /me -> TokenExpired -> persisted reauth_required with actionable hint.
	err := te.reg.Use(ctx, "pr_1", acct.Ref(), func(ctx context.Context, tok accounts.Token) error {
		_, callErr := api.Me(ctx, tok.Value)
		return callErr
	})
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeReauthRequired {
		t.Fatalf("first Use err = %v, want reauth_required", err)
	}
	if !strings.Contains(e.Hint, "accounts_connect") || !strings.Contains(e.Hint, metafake.OneAccountHandle) {
		t.Errorf("hint = %q, want accounts_connect and handle %q", e.Hint, metafake.OneAccountHandle)
	}
	if gotAcc, _ := e.Details["account"].(string); gotAcc != metafake.OneAccountHandle {
		t.Errorf("details.account = %q, want %q", gotAcc, metafake.OneAccountHandle)
	}
	if calls := len(mf.Inspect().Calls()); calls != 1 {
		t.Fatalf("Meta calls after first Use = %d, want 1", calls)
	}

	// Second Use must short-circuit with zero new Meta calls.
	fnCalled := false
	err2 := te.reg.Use(ctx, "pr_1", acct.Ref(), func(ctx context.Context, tok accounts.Token) error {
		fnCalled = true
		_, callErr := api.Me(ctx, tok.Value)
		return callErr
	})
	e2, ok := errs.As(err2)
	if !ok || e2.Code != errs.CodeReauthRequired {
		t.Fatalf("second Use err = %v, want reauth_required", err2)
	}
	if fnCalled {
		t.Errorf("second Use invoked fn despite sticky reauth_required status")
	}
	if calls := len(mf.Inspect().Calls()); calls != 1 {
		t.Fatalf("Meta calls after second Use = %d, want still 1", calls)
	}
}
