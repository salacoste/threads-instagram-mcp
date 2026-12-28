package accounts_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

const testRedirectURI = "https://cb.example/oauth/meta/callback"

func newOAuthFixture(t *testing.T, db *testkit.DB, clk clock.Clock, mf *metafake.Fake) (*testEnv, *accounts.Connector) {
	t.Helper()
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
	return te, conn
}

func approveAndExtract(t *testing.T, mf *metafake.Fake, authURL string, grant metafake.Grant) (state, code string) {
	t.Helper()
	redir, err := mf.OAuth().Approve(authURL, grant)
	if err != nil {
		t.Fatalf("mf.OAuth().Approve: %v", err)
	}
	u, err := url.Parse(redir)
	if err != nil {
		t.Fatalf("parse redirect: %v", err)
	}
	return u.Query().Get("state"), u.Query().Get("code")
}

// T-03-04-3
// FR-013 AC1
func TestFlow_Connect_HappyPath(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)
	synctest.Test(t, func(t *testing.T) {
		clk := clock.Real{}
		mf := metafake.New(t)
		mf.Seed("one-account")
		te, conn := newOAuthFixture(t, db, clk, mf)

		start, err := conn.StartConnect(ctx, "pr_1", []string{"threads.write", "threads.read"})
		if err != nil {
			t.Fatalf("StartConnect: %v", err)
		}

		// Verify raw state is NOT stored in oauth_states (only its hash).
		var rawCount int
		if err := db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM oauth_states WHERE state = ?`, start.State).Scan(&rawCount); err != nil {
			t.Fatalf("query oauth_states: %v", err)
		}
		if rawCount != 0 {
			t.Fatalf("raw state was stored in oauth_states; must store hash only")
		}

		state, code := approveAndExtract(t, mf, start.AuthorizeURL, metafake.Grant{})
		res, err := conn.Callback(ctx, "pr_1", state, code)
		if err != nil {
			t.Fatalf("Callback: %v", err)
		}
		if res.Account.Handle != metafake.OneAccountHandle {
			t.Errorf("Handle = %q, want %q", res.Account.Handle, metafake.OneAccountHandle)
		}
		if len(res.MissingScopes) != 0 {
			t.Errorf("MissingScopes = %v, want empty", res.MissingScopes)
		}

		list, err := te.reg.List(ctx, "pr_1")
		if err != nil {
			t.Fatalf("Registry.List: %v", err)
		}
		if len(list) != 1 {
			t.Fatalf("Registry.List len = %d, want 1", len(list))
		}
		got := list[0]
		if got.Handle != metafake.OneAccountHandle ||
			got.Platform != accounts.PlatformThreads ||
			got.Status != accounts.StatusActive ||
			got.AuthProfile != accounts.AuthProfileThreadsOAuth {
			t.Errorf("listed account = %+v", got)
		}
		if got.GrantExpiresAt.IsZero() {
			t.Errorf("GrantExpiresAt was not populated from debug_token")
		}
	})
}

// T-03-04-4
// FR-013 AC2
func TestFlow_Connect_ExchangesToLongLived(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)
	synctest.Test(t, func(t *testing.T) {
		clk := clock.Real{}
		mf := metafake.New(t)
		mf.Seed("one-account")
		te, conn := newOAuthFixture(t, db, clk, mf)

		start, err := conn.StartConnect(ctx, "pr_1", []string{"threads.write"})
		if err != nil {
			t.Fatalf("StartConnect: %v", err)
		}
		state, code := approveAndExtract(t, mf, start.AuthorizeURL, metafake.Grant{})

		beforeNow := clk.Now().UTC()
		res, err := conn.Callback(ctx, "pr_1", state, code)
		if err != nil {
			t.Fatalf("Callback: %v", err)
		}

		// Verify call order: exactly 1 oauth_access_token followed by 1 exchange_long_lived.
		calls := mf.Inspect().Calls()
		var oauthIdx, exchIdx, oauthCount, exchCount int
		oauthIdx, exchIdx = -1, -1
		for i, c := range calls {
			switch c.Endpoint {
			case "oauth_access_token":
				oauthCount++
				oauthIdx = i
			case "exchange_long_lived":
				exchCount++
				exchIdx = i
			}
		}
		if oauthCount != 1 || exchCount != 1 || oauthIdx < 0 || exchIdx <= oauthIdx {
			t.Fatalf("unexpected OAuth exchange calls: oauthCount=%d (idx %d), exchCount=%d (idx %d), all=%+v",
				oauthCount, oauthIdx, exchCount, exchIdx, calls)
		}

		// Stored token must be long-lived with expires_at = now + 60d and source = oauth.
		tok, err := te.tokens.Get(ctx, "pr_1", res.Account.ID, accounts.TokenKindLongLived)
		if err != nil {
			t.Fatalf("TokenStore.Get: %v", err)
		}
		if !strings.HasPrefix(tok.Value, "mf_long_tok_") {
			t.Errorf("stored token = %q, want long-lived mf_long_tok_*", tok.Value)
		}
		if tok.Source != accounts.TokenSourceOAuth {
			t.Errorf("token source = %q, want %q", tok.Source, accounts.TokenSourceOAuth)
		}
		// Meta's long-lived token fixture returns expires_in=5183944 (~60d).
		wantExp := beforeNow.Add(5183944 * time.Second)
		if diff := tok.ExpiresAt.Sub(wantExp); diff < -2*time.Second || diff > 2*time.Second {
			t.Errorf("token expires_at = %v, want ~%v", tok.ExpiresAt, wantExp)
		}

		// Short-lived token value ("mf_short_tok_") must not appear anywhere in storage.
		rawDB := testkit.RawStorageBytes(t, db)
		if bytes.Contains(rawDB, []byte("mf_short_tok_")) {
			t.Errorf("short-lived token leaked into database storage")
		}
	})
}

// T-03-04-5
// FR-013 AC2
func TestFlow_Connect_MissingScopes_Hint(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	mf := metafake.New(t)
	mf.Seed("one-account")
	_, conn := newOAuthFixture(t, db, clk, mf)

	start, err := conn.StartConnect(ctx, "pr_1", []string{"threads.write"})
	if err != nil {
		t.Fatalf("StartConnect: %v", err)
	}
	state, code := approveAndExtract(t, mf, start.AuthorizeURL, metafake.Grant{
		Scopes: []string{accounts.ScopeThreadsBasic},
	})

	res, err := conn.Callback(ctx, "pr_1", state, code)
	if err != nil {
		t.Fatalf("Callback: %v", err)
	}
	wantMissing := []string{accounts.ScopeThreadsContentPublish}
	if !slices.Equal(res.MissingScopes, wantMissing) {
		t.Errorf("MissingScopes = %v, want %v", res.MissingScopes, wantMissing)
	}
	if !strings.Contains(res.Hint, accounts.ScopeThreadsContentPublish) || !strings.Contains(strings.ToLower(res.Hint), "reconnect") {
		t.Errorf("Hint = %q, want missing scope name and reconnect instruction", res.Hint)
	}
}

// T-03-04-6
// FR-013 AC3
func TestFlow_Connect_Reconnect_UpdatesSameRow(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	mf := metafake.New(t)
	mf.Seed("one-account")
	te, conn := newOAuthFixture(t, db, clk, mf)

	// First connect -> T1.
	s1, err := conn.StartConnect(ctx, "pr_1", []string{"threads.write"})
	if err != nil {
		t.Fatalf("StartConnect #1: %v", err)
	}
	st1, code1 := approveAndExtract(t, mf, s1.AuthorizeURL, metafake.Grant{})
	res1, err := conn.Callback(ctx, "pr_1", st1, code1)
	if err != nil {
		t.Fatalf("Callback #1: %v", err)
	}
	t1, err := te.tokens.Get(ctx, "pr_1", res1.Account.ID, accounts.TokenKindLongLived)
	if err != nil {
		t.Fatalf("Get T1: %v", err)
	}

	// Second connect -> T2.
	s2, err := conn.StartConnect(ctx, "pr_1", []string{"threads.write"})
	if err != nil {
		t.Fatalf("StartConnect #2: %v", err)
	}
	st2, code2 := approveAndExtract(t, mf, s2.AuthorizeURL, metafake.Grant{})
	res2, err := conn.Callback(ctx, "pr_1", st2, code2)
	if err != nil {
		t.Fatalf("Callback #2: %v", err)
	}
	if res2.Account.ID != res1.Account.ID {
		t.Errorf("reconnect changed account ID: %q -> %q", res1.Account.ID, res2.Account.ID)
	}

	var count int
	if err := db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts WHERE principal_id = 'pr_1'`).Scan(&count); err != nil {
		t.Fatalf("count accounts: %v", err)
	}
	if count != 1 {
		t.Errorf("accounts row count = %d, want 1", count)
	}

	t2, err := te.tokens.Get(ctx, "pr_1", res1.Account.ID, accounts.TokenKindLongLived)
	if err != nil {
		t.Fatalf("Get T2: %v", err)
	}
	if t2.Value == t1.Value {
		t.Errorf("expected T2 != T1 after reconnect, both were %q", t2.Value)
	}
}

// T-03-04-7
// FR-013 AC1
func TestFlow_Connect_BadState_Rejected(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)

	synctest.Test(t, func(t *testing.T) {
		clk := clock.Real{}
		mf := metafake.New(t)
		mf.Seed("one-account")
		te, conn := newOAuthFixture(t, db, clk, mf)

		// 1. Unknown state.
		if _, err := conn.Callback(ctx, "pr_1", "totally-unknown-state", "mf_code_9999"); err == nil {
			t.Fatal("unknown state accepted, want error")
		} else if e, ok := errs.As(err); !ok || e.Code != errs.CodeInvalidArgument {
			t.Errorf("unknown state err = %v, want invalid_argument", err)
		}

		// 2. Expired state (>10m after StartConnect in synctest bubble).
		startExp, err := conn.StartConnect(ctx, "pr_1", nil)
		if err != nil {
			t.Fatalf("StartConnect(expired): %v", err)
		}
		stExp, codeExp := approveAndExtract(t, mf, startExp.AuthorizeURL, metafake.Grant{})
		time.Sleep(11 * time.Minute)
		if _, err := conn.Callback(ctx, "pr_1", stExp, codeExp); err == nil {
			t.Fatal("expired state accepted, want error")
		} else if e, ok := errs.As(err); !ok || e.Code != errs.CodeInvalidArgument {
			t.Errorf("expired state err = %v, want invalid_argument", err)
		}

		// 3. State from another principal -> rejected, 0 Meta calls, 0 accounts.
		startOther, err := conn.StartConnect(ctx, "pr_1", nil)
		if err != nil {
			t.Fatalf("StartConnect(other): %v", err)
		}
		stOther, codeOther := approveAndExtract(t, mf, startOther.AuthorizeURL, metafake.Grant{})
		if _, err := conn.Callback(ctx, "pr_2", stOther, codeOther); err == nil {
			t.Fatal("other principal state accepted, want error")
		} else if e, ok := errs.As(err); !ok || e.Code != errs.CodeInvalidArgument {
			t.Errorf("other principal err = %v, want invalid_argument", err)
		}

		// Confirm zero Meta calls and zero accounts up to this point.
		if len(mf.Inspect().Calls()) != 0 {
			t.Fatalf("Meta calls after rejected states = %d, want 0", len(mf.Inspect().Calls()))
		}
		if accts, err := te.reg.List(ctx, "pr_1"); err != nil || len(accts) != 0 {
			t.Fatalf("accounts after rejected states = %d (err=%v), want 0", len(accts), err)
		}

		// 4. Consume valid state once, then replay -> rejected with no extra Meta calls.
		if _, err := conn.Callback(ctx, "pr_1", stOther, codeOther); err != nil {
			t.Fatalf("first valid Callback failed: %v", err)
		}
		callsAfterFirst := len(mf.Inspect().Calls())
		if _, err := conn.Callback(ctx, "pr_1", stOther, codeOther); err == nil {
			t.Fatal("reused state accepted, want error")
		} else if e, ok := errs.As(err); !ok || e.Code != errs.CodeInvalidArgument {
			t.Errorf("reused state err = %v, want invalid_argument", err)
		}
		if len(mf.Inspect().Calls()) != callsAfterFirst {
			t.Errorf("reused state triggered extra Meta calls: %d -> %d", callsAfterFirst, len(mf.Inspect().Calls()))
		}
	})
}

// T-03-04-8
// FR-013 AC1
func TestCallbackHandler_HTTPResponses(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	mf := metafake.New(t)
	mf.Seed("one-account")
	te, conn := newOAuthFixture(t, db, clk, mf)

	handler := accounts.NewCallbackHandler(conn, nil)

	// Bad state -> HTTP 400 and no Meta calls.
	recBad := httptest.NewRecorder()
	reqBad := httptest.NewRequest(http.MethodGet, "/oauth/meta/callback?state=bogus&code=c1", nil)
	handler.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Errorf("bad state status = %d, want 400", recBad.Code)
	}
	if len(mf.Inspect().Calls()) != 0 {
		t.Errorf("bad state made %d Meta calls, want 0", len(mf.Inspect().Calls()))
	}

	// Denied consent -> HTTP 400.
	recDeny := httptest.NewRecorder()
	reqDeny := httptest.NewRequest(http.MethodGet, "/oauth/meta/callback?error=access_denied&state=s1", nil)
	handler.ServeHTTP(recDeny, reqDeny)
	if recDeny.Code != http.StatusBadRequest {
		t.Errorf("access_denied status = %d, want 400", recDeny.Code)
	}

	// Happy path with missing scope -> HTTP 200 HTML naming handle and missing scope, never a token.
	start, err := conn.StartConnect(ctx, "pr_1", []string{"threads.write"})
	if err != nil {
		t.Fatalf("StartConnect: %v", err)
	}
	state, code := approveAndExtract(t, mf, start.AuthorizeURL, metafake.Grant{
		Scopes: []string{accounts.ScopeThreadsBasic},
	})
	recOK := httptest.NewRecorder()
	reqOK := httptest.NewRequest(http.MethodGet, "/oauth/meta/callback?state="+url.QueryEscape(state)+"&code="+url.QueryEscape(code), nil)
	handler.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("happy callback status = %d, want 200; body=%s", recOK.Code, recOK.Body.String())
	}
	body := recOK.Body.String()
	if !strings.Contains(body, metafake.OneAccountHandle) {
		t.Errorf("callback HTML missing handle %q: %s", metafake.OneAccountHandle, body)
	}
	if !strings.Contains(body, accounts.ScopeThreadsContentPublish) {
		t.Errorf("callback HTML missing missing-scope hint: %s", body)
	}
	if strings.Contains(body, "mf_long_tok_") || strings.Contains(body, "mf_short_tok_") || strings.Contains(body, code) {
		t.Errorf("callback HTML leaked token or code: %s", body)
	}
	if accts, err := te.reg.List(ctx, "pr_1"); err != nil || len(accts) != 1 {
		t.Errorf("accounts list = %d (err=%v), want 1", len(accts), err)
	}
}
