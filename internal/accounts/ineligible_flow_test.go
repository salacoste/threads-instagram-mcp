package accounts_test

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

// T-03-07-4
// FR-016 AC3
func TestFlow_Ineligible_AfterRuleDate_Sticky(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)

	synctest.Test(t, func(t *testing.T) {
		targetDate := time.Date(2027, 3, 23, 0, 0, 0, 0, time.UTC)
		clk := newOffsetClock(targetDate)

		mf := metafake.New(t)
		mf.Clock().Advance(targetDate.Sub(mf.Clock().Now()))
		mf.Seed("account-private")
		mf.SeedApp(metafake.App{
			ClientID:     "app_1",
			ClientSecret: "secret_1",
			RedirectURIs: []string{testRedirectURI},
		})

		te := newTestEnvWithDB(t, db, clk)
		api := newThreadsAPI(mf, clk, nil)
		conn := accounts.NewConnector(te.db.DB, te.reg, te.tokens, api, clk, accounts.OAuthConfig{
			ClientID:     "app_1",
			ClientSecret: "secret_1",
			RedirectURI:  testRedirectURI,
		})

		acct := seedAccountAndToken(
			t, te, "pr_1", metafake.OneAccountID, metafake.OneAccountHandle,
			metafake.OneAccountToken, accounts.TokenSourceOAuth,
			targetDate, targetDate.Add(60*24*time.Hour), targetDate.Add(90*24*time.Hour),
			[]string{accounts.ScopeThreadsBasic},
		)

		// 1st Use at 2027-03-23 hits /me -> account_ineligible -> status becomes sticky 'ineligible'.
		err := te.reg.Use(ctx, "pr_1", acct.Ref(), func(ctx context.Context, tok accounts.Token) error {
			_, callErr := api.Me(ctx, tok.Value)
			return callErr
		})
		if e, ok := errs.As(err); !ok || e.Code != errs.CodeAccountIneligible {
			t.Fatalf("first Use err = %v, want account_ineligible", err)
		}
		gotAcct, err := te.reg.Get(ctx, "pr_1", acct.ID)
		if err != nil {
			t.Fatalf("Registry.Get: %v", err)
		}
		if gotAcct.Status != accounts.StatusIneligible {
			t.Fatalf("status after 2027-03-23 ineligible = %q, want %q", gotAcct.Status, accounts.StatusIneligible)
		}
		if calls := len(mf.Inspect().Calls()); calls != 1 {
			t.Fatalf("Meta calls after 1st Use = %d, want 1", calls)
		}

		// 2nd Use must short-circuit with NO new Meta call.
		err2 := te.reg.Use(ctx, "pr_1", acct.Ref(), func(ctx context.Context, tok accounts.Token) error {
			_, callErr := api.Me(ctx, tok.Value)
			return callErr
		})
		if e, ok := errs.As(err2); !ok || e.Code != errs.CodeAccountIneligible {
			t.Fatalf("second Use err = %v, want account_ineligible", err2)
		}
		if calls := len(mf.Inspect().Calls()); calls != 1 {
			t.Fatalf("Meta calls after 2nd Use = %d, want still 1", calls)
		}

		// Reconnect via Connector.Callback resets status back to active and Use succeeds.
		start, err := conn.StartConnect(ctx, "pr_1", nil)
		if err != nil {
			t.Fatalf("StartConnect: %v", err)
		}
		state, code := approveAndExtract(t, mf, start.AuthorizeURL, metafake.Grant{})
		res, err := conn.Callback(ctx, "pr_1", state, code)
		if err != nil {
			t.Fatalf("Callback reconnect: %v", err)
		}
		if res.Account.ID != acct.ID || res.Account.Status != accounts.StatusActive {
			t.Fatalf("reconnected account = %+v, want id=%s status=active", res.Account, acct.ID)
		}

		callsBeforeUse := len(mf.Inspect().Calls())
		err3 := te.reg.Use(ctx, "pr_1", acct.Ref(), func(ctx context.Context, tok accounts.Token) error {
			_, callErr := api.Me(ctx, tok.Value)
			return callErr
		})
		if err3 != nil {
			t.Fatalf("Use after reconnect = %v, want nil", err3)
		}
		if len(mf.Inspect().Calls()) != callsBeforeUse+1 {
			t.Errorf("Use after reconnect did not reach Meta")
		}
	})
}

// T-03-07-5
// FR-016 AC3
func TestFlow_Ineligible_BeforeRuleDate_NotSticky(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)

	synctest.Test(t, func(t *testing.T) {
		targetDate := time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)
		clk := newOffsetClock(targetDate)

		mf := metafake.New(t)
		mf.Clock().Advance(targetDate.Sub(mf.Clock().Now()))
		mf.Seed("account-private")

		te := newTestEnvWithDB(t, db, clk)
		api := newThreadsAPI(mf, clk, nil)

		acct := seedAccountAndToken(
			t, te, "pr_1", metafake.OneAccountID, metafake.OneAccountHandle,
			metafake.OneAccountToken, accounts.TokenSourceOAuth,
			targetDate, targetDate.Add(60*24*time.Hour), targetDate.Add(90*24*time.Hour),
			[]string{accounts.ScopeThreadsBasic},
		)

		// Both Use calls before 2027-03-22 must reach Meta, return account_ineligible, and leave status active.
		for i := 1; i <= 2; i++ {
			err := te.reg.Use(ctx, "pr_1", acct.Ref(), func(ctx context.Context, tok accounts.Token) error {
				_, callErr := api.Me(ctx, tok.Value)
				return callErr
			})
			if e, ok := errs.As(err); !ok || e.Code != errs.CodeAccountIneligible {
				t.Fatalf("Use #%d err = %v, want account_ineligible", i, err)
			}
		}

		if calls := len(mf.Inspect().Calls()); calls != 2 {
			t.Errorf("Meta calls before rule date = %d, want 2", calls)
		}
		gotAcct, err := te.reg.Get(ctx, "pr_1", acct.ID)
		if err != nil {
			t.Fatalf("Registry.Get: %v", err)
		}
		if gotAcct.Status != accounts.StatusActive {
			t.Errorf("status before 2027-03-22 = %q, want %q", gotAcct.Status, accounts.StatusActive)
		}
	})
}
