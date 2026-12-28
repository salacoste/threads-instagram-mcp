package authserver

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// AuthCallbackError causes an HTML error page response with NO redirect (e.g. invalid/missing CSRF state).
type AuthCallbackError struct {
	Status  int
	Reason  string
	Message string
}

func (e *AuthCallbackError) Error() string {
	return fmt.Sprintf("%s: %s", e.Reason, e.Message)
}

// AuthRedirectError causes an OAuth error redirect back to the client's verified redirect_uri
// (e.g. access_denied or server_error).
type AuthRedirectError struct {
	Code        string
	Description string
}

func (e *AuthRedirectError) Error() string {
	return fmt.Sprintf("%s: %s", e.Code, e.Description)
}

// ThreadsAuthConfig configures ThreadsAuthenticator (STORY-11-06 / FR-082 AC1).
type ThreadsAuthConfig struct {
	PublicURL   string
	DB          *store.DB
	Clock       clock.Clock
	Registry    *accounts.Registry
	Tokens      *accounts.TokenStore
	Connector   *accounts.Connector
	API         threads.ThreadsAPI
	OAuth       accounts.OAuthConfig
	Sessions    *SessionStore
	Audit       *audit.Log
	SecretReg   *obs.SecretRegistry
	Scopes      []string
	StateTTL    time.Duration
	Rand        io.Reader
}

// ThreadsAuthenticator implements Authenticator by federating AS login through Meta Threads OAuth,
// atomically upserting the principal + account via accounts.Registry.UpsertFromFederation, sealing
// the long-lived token into the vault/tokens table, and issuing an AS session cookie (STORY-11-06).
type ThreadsAuthenticator struct {
	publicURL string
	isHTTPS   bool
	db        *store.DB
	clk       clock.Clock
	registry  *accounts.Registry
	tokens    *accounts.TokenStore
	connector *accounts.Connector
	api       threads.ThreadsAPI
	oauthCfg  accounts.OAuthConfig
	sessions  *SessionStore
	audit     *audit.Log
	reg       *obs.SecretRegistry
	scopes    []string
	stateTTL  time.Duration
	rand      io.Reader
}

var _ Authenticator = (*ThreadsAuthenticator)(nil)

// NewThreadsAuthenticator builds a ThreadsAuthenticator.
func NewThreadsAuthenticator(cfg ThreadsAuthConfig) *ThreadsAuthenticator {
	clk := cfg.Clock
	if clk == nil {
		clk = clock.Real{}
	}
	reg := cfg.SecretReg
	if reg == nil {
		reg = obs.DefaultRegistry()
	}
	pub := normalizePublicURL(cfg.PublicURL)
	sessions := cfg.Sessions
	if sessions == nil && cfg.DB != nil {
		sessions = NewSessionStore(cfg.DB, clk, pub, reg)
	}
	scopes := append([]string(nil), cfg.Scopes...)
	if len(scopes) == 0 {
		scopes = []string{accounts.ScopeThreadsBasic}
	}
	ttl := cfg.StateTTL
	if ttl <= 0 {
		ttl = DefaultLoginStateTTL
	}
	oauthCfg := cfg.OAuth
	if oauthCfg.RedirectURI == "" && pub != "" {
		oauthCfg.RedirectURI = pub + "/oauth/meta/callback"
	}
	conn := cfg.Connector
	if conn == nil && cfg.DB != nil {
		conn = accounts.NewConnector(cfg.DB, cfg.Registry, cfg.Tokens, cfg.API, clk, oauthCfg)
	}
	return &ThreadsAuthenticator{
		publicURL: pub,
		isHTTPS:   isHTTPSURL(pub),
		db:        cfg.DB,
		clk:       clk,
		registry:  cfg.Registry,
		tokens:    cfg.Tokens,
		connector: conn,
		api:       cfg.API,
		oauthCfg:  oauthCfg,
		sessions:  sessions,
		audit:     cfg.Audit,
		reg:       reg,
		scopes:    scopes,
		stateTTL:  ttl,
		rand:      cfg.Rand,
	}
}

// Sessions returns the SessionStore used to issue and verify AS session cookies.
func (a *ThreadsAuthenticator) Sessions() *SessionStore {
	return a.sessions
}

// Begin persists the pending authorization request in as_pending_logins keyed by sha256(state),
// sets the HttpOnly anti-CSRF login cookie, and redirects the browser to Meta Threads OAuth.
func (a *ThreadsAuthenticator) Begin(w http.ResponseWriter, r *http.Request, pending PendingAuthz) {
	if a == nil || a.db == nil || a.connector == nil {
		writeHTMLError(w, http.StatusInternalServerError, "server_error", "federation authenticator not configured")
		return
	}

	rawState, err := randomToken(a.rand, oauthSecretBytes)
	if err != nil {
		writeHTMLError(w, http.StatusInternalServerError, "server_error", "failed to generate login state")
		return
	}
	if a.reg != nil {
		a.reg.Register(rawState)
	}

	authURL, err := a.connector.AuthorizeURL(rawState, a.scopes)
	if err != nil {
		writeHTMLError(w, http.StatusInternalServerError, "server_error", "failed to build Threads authorize URL")
		return
	}

	now := a.clk.Now().UTC()
	expiresAt := now.Add(a.stateTTL)
	_, err = a.db.SQL().ExecContext(r.Context(), `
		INSERT INTO as_pending_logins (
			state_hash, client_id, redirect_uri, client_state,
			code_challenge, resource, scope, expires_at, used_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, '')
	`,
		sha256Hex(rawState),
		pending.ClientID,
		pending.RedirectURI,
		pending.State,
		pending.Challenge,
		pending.Resource,
		pending.Scope,
		formatTime(expiresAt),
	)
	if err != nil {
		writeHTMLError(w, http.StatusInternalServerError, "server_error", "failed to store pending login")
		return
	}

	http.SetCookie(w, &http.Cookie{ // #nosec G124 -- Secure=true on HTTPS public URLs; false only for loopback HTTP tests
		Name:     LoginCookieName(a.publicURL),
		Value:    rawState,
		Path:     "/",
		Expires:  expiresAt,
		MaxAge:   int(a.stateTTL.Seconds()),
		HttpOnly: true,
		Secure:   a.isHTTPS,
		SameSite: http.SameSiteLaxMode,
	})
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, authURL, http.StatusFound)
}

// Complete verifies the anti-CSRF login cookie and pending state row, exchanges the Meta code
// for a long-lived Threads token, fetches /me, atomically upserts the principal and account
// via Registry.UpsertFromFederation, and seals the long-lived token in TokenStore (source="oauth").
func (a *ThreadsAuthenticator) Complete(r *http.Request) (Principal, PendingAuthz, error) {
	if a == nil || a.db == nil || a.registry == nil || a.tokens == nil || a.api == nil {
		return Principal{}, PendingAuthz{}, &AuthCallbackError{
			Status:  http.StatusInternalServerError,
			Reason:  "server_error",
			Message: "federation authenticator not initialized",
		}
	}

	q := r.URL.Query()
	rawState := q.Get("state")
	if rawState == "" {
		return Principal{}, PendingAuthz{}, &AuthCallbackError{
			Status:  http.StatusBadRequest,
			Reason:  "invalid_state",
			Message: "missing state parameter",
		}
	}

	// Verify state matches the HttpOnly anti-CSRF cookie before touching Meta APIs (STORY-11-06 AC3).
	loginCookie, err := r.Cookie(LoginCookieName(a.publicURL))
	if err != nil || subtle.ConstantTimeCompare([]byte(loginCookie.Value), []byte(rawState)) != 1 {
		return Principal{}, PendingAuthz{}, &AuthCallbackError{
			Status:  http.StatusBadRequest,
			Reason:  "invalid_state",
			Message: "login cookie missing or does not match state",
		}
	}

	// Atomically look up and consume the pending login row.
	pending, err := a.consumePendingLogin(r.Context(), rawState)
	if err != nil {
		return Principal{}, PendingAuthz{}, err
	}

	// Handle Meta error callback (e.g. error=access_denied, STORY-11-06 AC4).
	if oauthErr := q.Get("error"); oauthErr != "" {
		return Principal{}, pending, &AuthRedirectError{
			Code:        oauthErr,
			Description: q.Get("error_description"),
		}
	}

	code := q.Get("code")
	if code == "" {
		return Principal{}, pending, &AuthRedirectError{
			Code:        "server_error",
			Description: "missing authorization code from Meta",
		}
	}
	a.registerSecret(code)

	ctx := r.Context()

	// 1. Exchange Meta code for short-lived token (never stored).
	shortTok, err := a.api.ExchangeCode(ctx, threads.ExchangeCodeRequest{
		ClientID:     a.oauthCfg.ClientID,
		ClientSecret: a.oauthCfg.ClientSecret,
		GrantType:    "authorization_code",
		RedirectURI:  a.oauthCfg.RedirectURI,
		Code:         code,
	})
	if err != nil {
		return Principal{}, pending, &AuthRedirectError{
			Code:        "server_error",
			Description: "upstream token exchange failed",
		}
	}
	a.registerSecret(shortTok.AccessToken)

	// 2. Exchange short-lived token for 60-day long-lived token.
	longTok, err := a.api.ExchangeLongLived(ctx, shortTok.AccessToken, a.oauthCfg.ClientSecret)
	if err != nil {
		return Principal{}, pending, &AuthRedirectError{
			Code:        "server_error",
			Description: "upstream long-lived token exchange failed",
		}
	}
	a.registerSecret(longTok.AccessToken)

	// 3. Inspect granted scopes & data-access expiry via debug_token (best effort on optional fields).
	dbg, dbgErr := a.api.DebugToken(ctx, longTok.AccessToken, longTok.AccessToken)

	// 4. Fetch /me to obtain authoritative meta_user_id and handle.
	profile, err := a.api.Me(ctx, longTok.AccessToken)
	if err != nil {
		return Principal{}, pending, &AuthRedirectError{
			Code:        "server_error",
			Description: "upstream profile lookup failed",
		}
	}

	metaUserID := strings.TrimSpace(profile.ID)
	if metaUserID == "" {
		metaUserID = strings.TrimSpace(string(shortTok.UserID))
	}
	if metaUserID == "" && dbgErr == nil {
		metaUserID = strings.TrimSpace(dbg.UserID)
	}
	if metaUserID == "" {
		return Principal{}, pending, &AuthRedirectError{
			Code:        "server_error",
			Description: "upstream profile missing user id",
		}
	}

	// Principal identity comes strictly from meta_user_id, never handle (STORY-11-06).
	subject := accounts.PlatformThreads + ":" + metaUserID

	// Check whether an account already exists (for audit action connected vs token_replaced).
	_, hadAccount := a.existingAccountID(ctx, subject, metaUserID)

	principalID, acct, err := a.registry.UpsertFromFederation(ctx, subject, profile.Username, metaUserID)
	if err != nil {
		return Principal{}, pending, &AuthRedirectError{
			Code:        "server_error",
			Description: "failed to upsert federated principal",
		}
	}

	now := a.clk.Now().UTC()
	var tokenExpiresAt time.Time
	switch {
	case longTok.ExpiresIn > 0:
		tokenExpiresAt = now.Add(time.Duration(longTok.ExpiresIn) * time.Second)
	case dbgErr == nil && dbg.ExpiresAt > 0:
		tokenExpiresAt = time.Unix(dbg.ExpiresAt, 0).UTC()
	default:
		tokenExpiresAt = now.Add(accounts.DefaultLongLivedDuration)
	}

	var grantedScopes []string
	if dbgErr == nil {
		grantedScopes = dbg.Scopes
		if dbg.DataAccessExpiresAt > 0 {
			grantExp := time.Unix(dbg.DataAccessExpiresAt, 0).UTC()
			_, _ = a.registry.UpsertAccount(ctx, accounts.UpsertAccountParams{
				PrincipalID:    principalID,
				Platform:       accounts.PlatformThreads,
				MetaUserID:     metaUserID,
				Handle:         profile.Username,
				AuthProfile:    accounts.AuthProfileThreadsOAuth,
				Status:         accounts.StatusActive,
				GrantExpiresAt: grantExp,
			})
		}
	}
	if len(grantedScopes) == 0 {
		grantedScopes = append([]string(nil), a.scopes...)
	}

	// Store ONLY the long-lived token encrypted in tokens (source="oauth").
	if err := a.tokens.Put(ctx, accounts.Token{
		AccountID:   acct.ID,
		Kind:        accounts.TokenKindLongLived,
		Value:       longTok.AccessToken,
		ExpiresAt:   tokenExpiresAt,
		RefreshedAt: now,
		Scopes:      grantedScopes,
		Source:      accounts.TokenSourceOAuth,
	}); err != nil {
		return Principal{}, pending, &AuthRedirectError{
			Code:        "server_error",
			Description: "failed to store encrypted token",
		}
	}

	if a.audit != nil {
		_, _ = a.audit.Append(ctx, audit.Entry{
			PrincipalID: principalID,
			Actor:       "authserver",
			Action:      "principal.login",
			Target:      principalID,
			Detail: map[string]any{
				"subject": subject,
			},
		})
		acctAction := "account.connected"
		if hadAccount {
			acctAction = "account.token_replaced"
		}
		_, _ = a.audit.Append(ctx, audit.Entry{
			PrincipalID: principalID,
			Actor:       "authserver",
			Action:      acctAction,
			Target:      acct.ID,
			Detail: map[string]any{
				"platform": accounts.PlatformThreads,
			},
		})
	}

	return Principal{ID: principalID, Subject: subject}, pending, nil
}

// CallbackHandler returns an http.Handler for /oauth/meta/callback (AS login path)
// that completes Threads federation, sets the __Host-tim_as / tim_as session cookie,
// clears the temporary login cookie, and finishes /authorize code issuance on srv.
func (a *ThreadsAuthenticator) CallbackHandler(srv *Server) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeHTMLError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET required")
			return
		}
		principal, pending, err := a.Complete(r)
		if err != nil {
			if srv != nil {
				srv.handleAuthError(w, r, pending, err)
				return
			}
			var cbErr *AuthCallbackError
			if errors.As(err, &cbErr) {
				writeHTMLError(w, cbErr.Status, cbErr.Reason, cbErr.Message)
				return
			}
			writeHTMLError(w, http.StatusBadRequest, "server_error", "federation callback failed")
			return
		}

		// Clear temporary login state cookie.
		http.SetCookie(w, &http.Cookie{ // #nosec G124 -- Secure=true on HTTPS public URLs; false only for loopback HTTP tests
			Name:     LoginCookieName(a.publicURL),
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			HttpOnly: true,
			Secure:   a.isHTTPS,
			SameSite: http.SameSiteLaxMode,
		})

		// Issue opaque AS session cookie (__Host-tim_as / tim_as) for EPIC-12 approval pages.
		if a.sessions != nil {
			rawSess, exp, sessErr := a.sessions.Create(r.Context(), principal)
			if sessErr == nil {
				a.sessions.SetCookie(w, rawSess, exp)
			}
		}

		if srv != nil {
			srv.FinishAuthorize(w, r, principal, pending)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("<!doctype html><html><body><h1>Signed in</h1></body></html>"))
	})
}

// HasPendingLogin reports whether rawState belongs to an AS federation login (allowing
// a shared /oauth/meta/callback router to dispatch between AS login and accounts_connect).
func (a *ThreadsAuthenticator) HasPendingLogin(ctx context.Context, rawState string) bool {
	if a == nil || a.db == nil || strings.TrimSpace(rawState) == "" {
		return false
	}
	var count int
	err := a.db.SQL().QueryRowContext(ctx, `
		SELECT COUNT(*) FROM as_pending_logins WHERE state_hash = ?
	`, sha256Hex(rawState)).Scan(&count)
	return err == nil && count > 0
}

func (a *ThreadsAuthenticator) consumePendingLogin(ctx context.Context, rawState string) (PendingAuthz, error) {
	stateHash := sha256Hex(rawState)
	now := a.clk.Now().UTC()

	tx, err := a.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return PendingAuthz{}, &AuthCallbackError{
			Status:  http.StatusInternalServerError,
			Reason:  "server_error",
			Message: "failed to begin state transaction",
		}
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	var (
		p          PendingAuthz
		expiresStr string
		usedAtStr  string
	)
	err = tx.QueryRowContext(ctx, `
		SELECT client_id, redirect_uri, client_state, code_challenge, resource, scope, expires_at, used_at
		FROM as_pending_logins
		WHERE state_hash = ?
	`, stateHash).Scan(
		&p.ClientID, &p.RedirectURI, &p.State, &p.Challenge,
		&p.Resource, &p.Scope, &expiresStr, &usedAtStr,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return PendingAuthz{}, &AuthCallbackError{
				Status:  http.StatusBadRequest,
				Reason:  "invalid_state",
				Message: "unknown login state",
			}
		}
		return PendingAuthz{}, &AuthCallbackError{
			Status:  http.StatusInternalServerError,
			Reason:  "server_error",
			Message: "failed to lookup login state",
		}
	}

	if usedAtStr != "" {
		return PendingAuthz{}, &AuthCallbackError{
			Status:  http.StatusBadRequest,
			Reason:  "invalid_state",
			Message: "login state already used",
		}
	}
	expiresAt := parseTime(expiresStr)
	if expiresAt.IsZero() || !now.Before(expiresAt) {
		return PendingAuthz{}, &AuthCallbackError{
			Status:  http.StatusBadRequest,
			Reason:  "invalid_state",
			Message: "login state expired",
		}
	}

	res, err := tx.ExecContext(ctx, `
		UPDATE as_pending_logins
		SET used_at = ?
		WHERE state_hash = ? AND used_at = ''
	`, formatTime(now), stateHash)
	if err != nil {
		return PendingAuthz{}, &AuthCallbackError{
			Status:  http.StatusInternalServerError,
			Reason:  "server_error",
			Message: "failed to consume login state",
		}
	}
	n, err := res.RowsAffected()
	if err != nil || n != 1 {
		return PendingAuthz{}, &AuthCallbackError{
			Status:  http.StatusBadRequest,
			Reason:  "invalid_state",
			Message: "login state already used",
		}
	}

	if err := tx.Commit(); err != nil {
		return PendingAuthz{}, &AuthCallbackError{
			Status:  http.StatusInternalServerError,
			Reason:  "server_error",
			Message: "failed to commit login state",
		}
	}
	committed = true
	return p, nil
}

func (a *ThreadsAuthenticator) existingAccountID(ctx context.Context, subject, metaUserID string) (string, bool) {
	var id string
	err := a.db.SQL().QueryRowContext(ctx, `
		SELECT a.id
		FROM accounts a
		JOIN principals p ON p.id = a.principal_id
		WHERE p.kind = ? AND p.subject = ? AND a.platform = ? AND a.meta_user_id = ?
	`, accounts.PrincipalKindOAuthSubject, subject, accounts.PlatformThreads, metaUserID).Scan(&id)
	if err != nil || id == "" {
		return "", false
	}
	return id, true
}

func (a *ThreadsAuthenticator) registerSecret(val string) {
	if val == "" {
		return
	}
	if a.reg != nil {
		a.reg.Register(val)
	}
	if a.tokens != nil {
		a.tokens.RegisterSecret(val)
	}
}
