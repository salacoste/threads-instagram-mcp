package authserver_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/authserver"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/graph"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

type federationEnv struct {
	db       *testkit.DB
	clk      *testkit.Clock
	mf       *metafake.Fake
	secReg   *obs.SecretRegistry
	tokens   *accounts.TokenStore
	registry *accounts.Registry
	auditLog *audit.Log
	auth     *authserver.ThreadsAuthenticator
	server   *authserver.Server
}

func newFederationEnv(t *testing.T, publicURL string, seed string) *federationEnv {
	t.Helper()
	ctx := context.Background()
	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	mf := metafake.New(t)
	mf.Seed(seed)

	cbURL := strings.TrimRight(publicURL, "/") + "/oauth/meta/callback"
	mf.SeedApp(metafake.App{
		ClientID:     "meta_app_1",
		ClientSecret: "meta_secret_1",
		RedirectURIs: []string{cbURL},
	})

	kek := testKEK()
	env := secrets.NewEnvelope(kek)
	secReg := obs.NewSecretRegistry()
	tokens := accounts.NewTokenStore(db.DB, env, clk, secReg)
	idg := testkit.SeqIDGen()
	registry := accounts.NewRegistry(db.DB, tokens, clk, idg)
	auditLog := audit.NewLog(db.DB, audit.WithClock(clk), audit.WithRegistry(secReg))

	api := threads.New(&graph.Client{
		Doer:  &http.Client{Transport: mf.RoundTripper()},
		Clock: clk,
	})
	oauthCfg := accounts.OAuthConfig{
		ClientID:     "meta_app_1",
		ClientSecret: "meta_secret_1",
		RedirectURI:  cbURL,
	}
	conn := accounts.NewConnector(db.DB, registry, tokens, api, clk, oauthCfg)

	if err := authserver.RegisterStaticClient(ctx, db.DB, clk, authserver.Client{
		ID:           testClientID,
		Name:         "Static Client",
		RedirectURIs: []string{testRedirectURI},
	}); err != nil {
		t.Fatalf("RegisterStaticClient: %v", err)
	}

	auth := authserver.NewThreadsAuthenticator(authserver.ThreadsAuthConfig{
		PublicURL: publicURL,
		DB:        db.DB,
		Clock:     clk,
		Registry:  registry,
		Tokens:    tokens,
		Connector: conn,
		API:       api,
		OAuth:     oauthCfg,
		Audit:     auditLog,
		SecretReg: secReg,
		Scopes:    []string{accounts.ScopeThreadsBasic, accounts.ScopeThreadsContentPublish},
	})

	srv := authserver.New(authserver.Config{
		PublicURL: publicURL,
		DB:        db.DB,
		Clock:     clk,
		IDs:       idg,
		Auth:      auth,
		Clients:   authserver.NewClientResolver(nil, db.DB),
		Audit:     auditLog,
		Registry:  secReg,
	})

	return &federationEnv{
		db:       db,
		clk:      clk,
		mf:       mf,
		secReg:   secReg,
		tokens:   tokens,
		registry: registry,
		auditLog: auditLog,
		auth:     auth,
		server:   srv,
	}
}

func runFederationLogin(t *testing.T, fe *federationEnv, grant metafake.Grant) (*httptest.ResponseRecorder, []*http.Cookie) {
	t.Helper()
	// 1. /authorize redirects to Meta authorize URL and sets login cookie.
	authRec := doAuthorize(t, fe.server, url.Values{
		"client_id":             {testClientID},
		"redirect_uri":          {testRedirectURI},
		"response_type":         {"code"},
		"code_challenge":        {testChallenge},
		"code_challenge_method": {"S256"},
		"resource":              {authserver.ResourceURL(fe.server.PublicURL())},
		"state":                 {"client-state-1"},
	})
	if authRec.Code != http.StatusFound {
		t.Fatalf("/authorize status = %d, want 302 (body: %s)", authRec.Code, authRec.Body.String())
	}
	metaAuthURL := authRec.Header().Get("Location")
	cookies := authRec.Result().Cookies()

	// 2. Meta approves and redirects to /oauth/meta/callback?code=...&state=...
	cbRedir, err := fe.mf.OAuth().Approve(metaAuthURL, grant)
	if err != nil {
		t.Fatalf("mf.OAuth().Approve: %v", err)
	}
	cbReq := httptest.NewRequest(http.MethodGet, cbRedir, nil)
	for _, c := range cookies {
		cbReq.AddCookie(c)
	}
	cbRec := httptest.NewRecorder()
	fe.auth.CallbackHandler(fe.server).ServeHTTP(cbRec, cbReq)
	return cbRec, cbRec.Result().Cookies()
}

// T-11-06-1
// FR-082 AC1
func TestFlow_ThreadsLogin_UpsertsPrincipalAndAccount(t *testing.T) {
	ctx := context.Background()
	fe := newFederationEnv(t, testPublicURL, "two-accounts")

	// 1. First login for user 1 (metafake.OneAccountID).
	cbRec, sessCookies := runFederationLogin(t, fe, metafake.Grant{AccountID: metafake.OneAccountID})
	if cbRec.Code != http.StatusFound {
		t.Fatalf("callback status = %d, want 302 (body: %s)", cbRec.Code, cbRec.Body.String())
	}
	loc, err := url.Parse(cbRec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse redirect: %v", err)
	}
	if loc.Query().Get("code") == "" || loc.Query().Get("state") != "client-state-1" || loc.Query().Get("iss") != testPublicURL {
		t.Fatalf("unexpected client redirect: %s", loc.String())
	}

	// Verify principal, account, and encrypted token row.
	wantSubject1 := "threads:" + metafake.OneAccountID
	var principalID string
	if err := fe.db.SQL().QueryRowContext(ctx, `SELECT id FROM principals WHERE kind='oauth_subject' AND subject=?`, wantSubject1).Scan(&principalID); err != nil {
		t.Fatalf("lookup principal %s: %v", wantSubject1, err)
	}
	accts, err := fe.registry.List(ctx, principalID)
	if err != nil || len(accts) != 1 {
		t.Fatalf("accounts for %s = %+v (err=%v), want 1", principalID, accts, err)
	}
	if accts[0].MetaUserID != metafake.OneAccountID || accts[0].Handle != metafake.OneAccountHandle {
		t.Errorf("unexpected account: %+v", accts[0])
	}

	var ct1 []byte
	var tokSource string
	if err := fe.db.SQL().QueryRowContext(ctx, `SELECT ct, source FROM tokens WHERE account_id = ? AND kind = 'long_lived'`, accts[0].ID).Scan(&ct1, &tokSource); err != nil {
		t.Fatalf("query tokens: %v", err)
	}
	if tokSource != accounts.TokenSourceOAuth {
		t.Errorf("tokens.source = %q, want oauth", tokSource)
	}
	opened1, err := fe.tokens.Get(ctx, principalID, accts[0].ID, accounts.TokenKindLongLived)
	if err != nil {
		t.Fatalf("TokenStore.Get: %v", err)
	}
	if bytes.Contains(ct1, []byte(opened1.Value)) {
		t.Fatal("token ciphertext contains raw Meta long-lived token!")
	}

	// Verify __Host-tim_as session cookie was issued and works via SessionLookup & SessionFrom (EPIC-12 handoff).
	reqWithSess := httptest.NewRequest(http.MethodGet, testPublicURL+"/approve/op_1", nil)
	foundSessionCookie := false
	for _, c := range sessCookies {
		if c.Name == authserver.SessionCookieNameHTTPS && c.Value != "" {
			foundSessionCookie = true
			if !c.HttpOnly || !c.Secure {
				t.Errorf("HTTPS session cookie must be HttpOnly and Secure: %+v", c)
			}
			reqWithSess.AddCookie(c)
		}
	}
	if !foundSessionCookie {
		t.Fatalf("missing %s session cookie; got %+v", authserver.SessionCookieNameHTTPS, sessCookies)
	}
	pFromLookup, ok := fe.auth.Sessions().LookupRequest(reqWithSess)
	if !ok || pFromLookup.ID != principalID || pFromLookup.Subject != wantSubject1 {
		t.Fatalf("SessionStore.LookupRequest = (%+v, %v), want %s", pFromLookup, ok, principalID)
	}
	pFromHelper, ok := authserver.SessionFrom(reqWithSess, fe.db.DB, fe.clk)
	if !ok || pFromHelper.ID != principalID {
		t.Fatalf("SessionFrom = (%+v, %v), want %s", pFromHelper, ok, principalID)
	}

	// 2. Re-login same user: principal & account counts unchanged, ciphertext rotated (AC2).
	cbRec2, _ := runFederationLogin(t, fe, metafake.Grant{AccountID: metafake.OneAccountID})
	if cbRec2.Code != http.StatusFound {
		t.Fatalf("re-login status = %d, want 302", cbRec2.Code)
	}
	var pCount, aCount int
	_ = fe.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM principals`).Scan(&pCount)
	_ = fe.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts`).Scan(&aCount)
	if pCount != 1 || aCount != 1 {
		t.Fatalf("after re-login counts = (principals=%d, accounts=%d), want (1, 1)", pCount, aCount)
	}
	var ct2 []byte
	_ = fe.db.SQL().QueryRowContext(ctx, `SELECT ct FROM tokens WHERE account_id = ? AND kind = 'long_lived'`, accts[0].ID).Scan(&ct2)
	if bytes.Equal(ct1, ct2) {
		t.Error("expected token ciphertext to change on re-login")
	}

	// 3. Second distinct user (SecondAccountID): gets its own isolated principal and account.
	cbRecBob, _ := runFederationLogin(t, fe, metafake.Grant{AccountID: metafake.SecondAccountID})
	if cbRecBob.Code != http.StatusFound {
		t.Fatalf("bob login status = %d, want 302", cbRecBob.Code)
	}
	wantSubject2 := "threads:" + metafake.SecondAccountID
	var bobPrincipal string
	if err := fe.db.SQL().QueryRowContext(ctx, `SELECT id FROM principals WHERE kind='oauth_subject' AND subject=?`, wantSubject2).Scan(&bobPrincipal); err != nil {
		t.Fatalf("lookup bob principal: %v", err)
	}
	if bobPrincipal == principalID {
		t.Fatal("second user received the same principal ID as first user")
	}
	bobAccts, _ := fe.registry.List(ctx, bobPrincipal)
	if len(bobAccts) != 1 || bobAccts[0].MetaUserID != metafake.SecondAccountID {
		t.Fatalf("bob accounts = %+v, want only meta_user_id %s", bobAccts, metafake.SecondAccountID)
	}

	// Verify session expires after 12h + 1s.
	fe.clk.Advance(authserver.DefaultSessionTTL + time.Second)
	if _, ok := fe.auth.Sessions().LookupRequest(reqWithSess); ok {
		t.Error("expired session cookie was still accepted")
	}
}

// T-11-06-2
// FR-082 AC1
func TestFlow_ThreadsLogin_CallbackFaults(t *testing.T) {
	t.Run("unknown_state", func(t *testing.T) {
		fe := newFederationEnv(t, testPublicURL, "one-account")
		req := httptest.NewRequest(http.MethodGet, testPublicURL+"/oauth/meta/callback?state=bogus&code=c1", nil)
		req.AddCookie(&http.Cookie{Name: authserver.LoginCookieNameHTTPS, Value: "bogus"})
		rec := httptest.NewRecorder()
		fe.auth.CallbackHandler(fe.server).ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		assertZeroAuthRows(t, fe)
		if got := countOAuthTokenCalls(fe.mf); got != 0 {
			t.Errorf("oauth_access_token calls = %d, want 0", got)
		}
	})

	t.Run("cookie_state_mismatch", func(t *testing.T) {
		fe := newFederationEnv(t, testPublicURL, "one-account")
		authRec := doAuthorize(t, fe.server, url.Values{
			"client_id":             {testClientID},
			"redirect_uri":          {testRedirectURI},
			"response_type":         {"code"},
			"code_challenge":        {testChallenge},
			"code_challenge_method": {"S256"},
			"resource":              {testResourceURL},
			"state":                 {"s1"},
		})
		cbRedir, err := fe.mf.OAuth().Approve(authRec.Header().Get("Location"), metafake.Grant{})
		if err != nil {
			t.Fatalf("Approve: %v", err)
		}
		req := httptest.NewRequest(http.MethodGet, cbRedir, nil)
		req.AddCookie(&http.Cookie{Name: authserver.LoginCookieNameHTTPS, Value: "different-cookie-state"})
		rec := httptest.NewRecorder()
		fe.auth.CallbackHandler(fe.server).ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		assertZeroAuthRows(t, fe)
		if got := countOAuthTokenCalls(fe.mf); got != 0 {
			t.Errorf("oauth_access_token calls = %d, want 0", got)
		}
	})

	t.Run("meta_access_denied", func(t *testing.T) {
		fe := newFederationEnv(t, testPublicURL, "one-account")
		authRec := doAuthorize(t, fe.server, url.Values{
			"client_id":             {testClientID},
			"redirect_uri":          {testRedirectURI},
			"response_type":         {"code"},
			"code_challenge":        {testChallenge},
			"code_challenge_method": {"S256"},
			"resource":              {testResourceURL},
			"state":                 {"client-st-denied"},
		})
		metaURL, _ := url.Parse(authRec.Header().Get("Location"))
		state := metaURL.Query().Get("state")

		req := httptest.NewRequest(http.MethodGet, testPublicURL+"/oauth/meta/callback?state="+url.QueryEscape(state)+"&error=access_denied", nil)
		for _, c := range authRec.Result().Cookies() {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		fe.auth.CallbackHandler(fe.server).ServeHTTP(rec, req)

		if rec.Code != http.StatusFound {
			t.Fatalf("status = %d, want 302", rec.Code)
		}
		loc, _ := url.Parse(rec.Header().Get("Location"))
		if loc.Query().Get("error") != "access_denied" || loc.Query().Get("state") != "client-st-denied" || loc.Query().Get("iss") != testPublicURL {
			t.Errorf("unexpected redirect: %s", loc.String())
		}
		assertZeroAuthRows(t, fe)
	})

	t.Run("exchange_5xx", func(t *testing.T) {
		fe := newFederationEnv(t, testPublicURL, "one-account")
		fe.mf.Faults().Add(metafake.Fault{
			Kind:     metafake.Status5xx,
			Endpoint: "oauth_access_token",
			Times:    1,
		})
		cbRec, _ := runFederationLogin(t, fe, metafake.Grant{})

		if cbRec.Code != http.StatusFound {
			t.Fatalf("status = %d, want 302", cbRec.Code)
		}
		loc, _ := url.Parse(cbRec.Header().Get("Location"))
		if loc.Query().Get("error") != "server_error" {
			t.Errorf("redirect error = %q, want server_error", loc.Query().Get("error"))
		}
		assertZeroAuthRows(t, fe)
	})
}

func countOAuthTokenCalls(mf *metafake.Fake) int {
	n := 0
	for _, c := range mf.Inspect().Calls() {
		if c.Endpoint == "oauth_access_token" || strings.HasSuffix(c.Path, "/oauth/access_token") {
			n++
		}
	}
	return n
}

func assertZeroAuthRows(t *testing.T, fe *federationEnv) {
	t.Helper()
	ctx := context.Background()
	for _, tbl := range []string{"principals", "accounts", "tokens"} {
		var n int
		if err := fe.db.SQL().QueryRowContext(ctx, "SELECT COUNT(*) FROM "+tbl).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", tbl, err)
		}
		if n != 0 {
			t.Errorf("table %s has %d rows, want 0", tbl, n)
		}
	}
}
