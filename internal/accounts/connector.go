package accounts

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/graph"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// OAuthConfig configures Meta Threads OAuth connection for Connector.
type OAuthConfig struct {
	AppID            string
	ClientID         string
	ClientSecret     string
	RedirectURI      string
	AuthorizeBaseURL string        // optional; derived from graph.DefaultBaseURL when empty
	StateTTL         time.Duration // optional; defaults to DefaultOAuthStateTTL (10m)
	DefaultToolsets  []string
}

// Connector implements the Meta Threads OAuth authorization, anti-CSRF state tracking,
// short-to-long token exchange, debug_token inspection, and account upsert (STORY-03-04).
type Connector struct {
	db       *store.DB
	registry *Registry
	tokens   *TokenStore
	api      threads.ThreadsAPI
	clk      clock.Clock
	cfg      OAuthConfig
}

// NewConnector constructs a Connector.
func NewConnector(db *store.DB, registry *Registry, tokens *TokenStore, api threads.ThreadsAPI, clk clock.Clock, cfg OAuthConfig) *Connector {
	if clk == nil {
		clk = clock.Real{}
	}
	if cfg.StateTTL <= 0 {
		cfg.StateTTL = DefaultOAuthStateTTL
	}
	if cfg.AppID == "" {
		cfg.AppID = cfg.ClientID
	}
	return &Connector{
		db:       db,
		registry: registry,
		tokens:   tokens,
		api:      api,
		clk:      clk,
		cfg:      cfg,
	}
}

// AuthorizeURL builds the Meta Threads OAuth authorize URL with sorted, deduplicated scopes (STORY-03-04 AC1).
func (c *Connector) AuthorizeURL(state string, scopes []string) (string, error) {
	if c == nil {
		return "", errs.New(errs.CodeInternal, "connector not initialized")
	}
	if strings.TrimSpace(c.cfg.ClientID) == "" {
		return "", errs.InvalidArgument("client_id", "OAuth client_id is required")
	}
	if strings.TrimSpace(c.cfg.RedirectURI) == "" {
		return "", errs.InvalidArgument("redirect_uri", "OAuth redirect_uri is required")
	}
	if strings.TrimSpace(state) == "" {
		return "", errs.InvalidArgument("state", "OAuth state is required")
	}

	baseURL, err := c.authorizeBaseURL()
	if err != nil {
		return "", err
	}
	u, err := url.Parse(baseURL)
	if err != nil {
		return "", fmt.Errorf("accounts: parse authorize base URL: %w", err)
	}

	cleanScopes := normalizeScopes(scopes)
	if len(cleanScopes) == 0 {
		cleanScopes = []string{ScopeThreadsBasic}
	}

	q := u.Query()
	q.Set("client_id", c.cfg.ClientID)
	q.Set("redirect_uri", c.cfg.RedirectURI)
	q.Set("scope", strings.Join(cleanScopes, ","))
	q.Set("response_type", "code")
	q.Set("state", state)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// StartConnect generates a 128-bit random anti-CSRF state, persists only its SHA-256 hash
// in oauth_states with a 10-minute TTL, and returns the Meta authorize URL.
func (c *Connector) StartConnect(ctx context.Context, principalID string, toolsets []string) (StartConnectResult, error) {
	if c == nil || c.db == nil {
		return StartConnectResult{}, errs.New(errs.CodeInternal, "connector not initialized")
	}
	if strings.TrimSpace(principalID) == "" {
		return StartConnectResult{}, errs.InvalidArgument("principal_id", "principal_id is required")
	}

	effectiveToolsets := toolsets
	if len(effectiveToolsets) == 0 && len(c.cfg.DefaultToolsets) > 0 {
		effectiveToolsets = c.cfg.DefaultToolsets
	}
	scopes := RequiredScopes(effectiveToolsets)

	rawState, err := generateRandomState()
	if err != nil {
		return StartConnectResult{}, fmt.Errorf("accounts: generate oauth state: %w", err)
	}
	authURL, err := c.AuthorizeURL(rawState, scopes)
	if err != nil {
		return StartConnectResult{}, err
	}

	now := c.clk.Now().UTC()
	expiresAt := now.Add(c.cfg.StateTTL)
	stateHash := hashState(rawState)

	// Store only the SHA-256 hash of state (never the raw state).
	// verifier carries the requested scopes so Callback computes missing_scopes accurately.
	_, err = c.db.SQL().ExecContext(ctx, `
		INSERT INTO oauth_states (state, principal_id, app_id, redirect_uri, verifier, expires_at, used_at)
		VALUES (?, ?, ?, ?, ?, ?, '')
	`, stateHash, principalID, c.cfg.AppID, c.cfg.RedirectURI, encodeScopes(scopes), formatTime(expiresAt))
	if err != nil {
		return StartConnectResult{}, fmt.Errorf("accounts: persist oauth state: %w", err)
	}

	return StartConnectResult{
		AuthorizeURL: authURL,
		State:        rawState,
		Scopes:       scopes,
		ExpiresAt:    expiresAt,
	}, nil
}

// Callback validates and consumes the one-time anti-CSRF state, exchanges code -> short-lived
// -> long-lived token, inspects the long-lived token via debug_token (scopes + 90-day grant expiry),
// fetches /me, upserts the account (preserving existing ID on reconnect and resetting status to active),
// and stores only the long-lived token with source='oauth' (STORY-03-04 AC2..6, STORY-03-07 AC4).
//
// If expectedPrincipal is non-empty, Callback verifies that the state belongs to expectedPrincipal
// before consuming it.
func (c *Connector) Callback(ctx context.Context, expectedPrincipal, state, code string) (ConnectResult, error) {
	if c == nil || c.db == nil || c.registry == nil || c.tokens == nil || c.api == nil {
		return ConnectResult{}, errs.New(errs.CodeInternal, "connector not initialized")
	}
	if strings.TrimSpace(state) == "" {
		return ConnectResult{}, errs.InvalidArgument("state", "OAuth state is required")
	}
	if strings.TrimSpace(code) == "" {
		return ConnectResult{}, errs.InvalidArgument("code", "OAuth authorization code is required")
	}

	// Register code immediately so it can never leak into logs.
	c.tokens.RegisterSecret(code)

	consumed, err := c.consumeState(ctx, expectedPrincipal, state)
	if err != nil {
		return ConnectResult{}, err
	}

	// 1. Exchange authorization code for short-lived token (never stored in DB).
	shortTok, err := c.api.ExchangeCode(ctx, threads.ExchangeCodeRequest{
		ClientID:     c.cfg.ClientID,
		ClientSecret: c.cfg.ClientSecret,
		GrantType:    "authorization_code",
		RedirectURI:  consumed.redirectURI,
		Code:         code,
	})
	if err != nil {
		return ConnectResult{}, err
	}
	c.tokens.RegisterSecret(shortTok.AccessToken)

	// 2. Exchange short-lived token for 60-day long-lived token.
	longTok, err := c.api.ExchangeLongLived(ctx, shortTok.AccessToken, c.cfg.ClientSecret)
	if err != nil {
		return ConnectResult{}, err
	}
	c.tokens.RegisterSecret(longTok.AccessToken)

	// 3. Inspect long-lived token via debug_token for granted scopes and data_access_expires_at.
	dbg, err := c.api.DebugToken(ctx, longTok.AccessToken, longTok.AccessToken)
	if err != nil {
		return ConnectResult{}, err
	}

	// 4. Fetch /me profile for Meta user ID and handle.
	profile, err := c.api.Me(ctx, longTok.AccessToken)
	if err != nil {
		return ConnectResult{}, err
	}

	metaUserID := strings.TrimSpace(profile.ID)
	if metaUserID == "" {
		metaUserID = strings.TrimSpace(string(shortTok.UserID))
	}
	if metaUserID == "" {
		metaUserID = strings.TrimSpace(dbg.UserID)
	}

	now := c.clk.Now().UTC()
	var tokenExpiresAt time.Time
	switch {
	case longTok.ExpiresIn > 0:
		tokenExpiresAt = now.Add(time.Duration(longTok.ExpiresIn) * time.Second)
	case dbg.ExpiresAt > 0:
		tokenExpiresAt = time.Unix(dbg.ExpiresAt, 0).UTC()
	default:
		tokenExpiresAt = now.Add(DefaultLongLivedDuration)
	}

	var grantExpiresAt time.Time
	if dbg.DataAccessExpiresAt > 0 {
		grantExpiresAt = time.Unix(dbg.DataAccessExpiresAt, 0).UTC()
	} else {
		grantExpiresAt = now.Add(DefaultGrantDuration)
	}

	// Upsert account: preserves existing ID on reconnect and resets status to active.
	acct, err := c.registry.UpsertAccount(ctx, UpsertAccountParams{
		PrincipalID:    consumed.principalID,
		Platform:       PlatformThreads,
		MetaUserID:     metaUserID,
		Handle:         profile.Username,
		AuthProfile:    AuthProfileThreadsOAuth,
		Status:         StatusActive,
		GrantExpiresAt: grantExpiresAt,
	})
	if err != nil {
		return ConnectResult{}, err
	}

	// Store ONLY the long-lived token (short-lived token is never persisted).
	grantedScopes := normalizeScopes(dbg.Scopes)
	if err := c.tokens.Put(ctx, Token{
		AccountID:   acct.ID,
		Kind:        TokenKindLongLived,
		Value:       longTok.AccessToken,
		ExpiresAt:   tokenExpiresAt,
		RefreshedAt: now,
		Scopes:      grantedScopes,
		Source:      TokenSourceOAuth,
	}); err != nil {
		return ConnectResult{}, err
	}

	missing := MissingScopes(grantedScopes, consumed.requestedScopes)
	hint := missingScopesHint(missing)

	acct.TokenExpiresAt = tokenExpiresAt
	acct.TokenSource = TokenSourceOAuth
	acct.Scopes = grantedScopes
	acct.MissingScopes = missing
	acct.Warnings = AccountWarnings(acct, now)

	return ConnectResult{
		Account:       acct,
		MissingScopes: missing,
		Hint:          hint,
	}, nil
}

type consumedState struct {
	principalID     string
	redirectURI     string
	requestedScopes []string
}

func (c *Connector) consumeState(ctx context.Context, expectedPrincipal, rawState string) (consumedState, error) {
	stateHash := hashState(rawState)
	now := c.clk.Now().UTC()

	tx, err := c.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return consumedState{}, fmt.Errorf("accounts: oauth state begin tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	var (
		rowPrincipal string
		redirectURI  string
		verifier     string
		expiresAtStr string
		usedAtStr    string
	)
	err = tx.QueryRowContext(ctx, `
		SELECT principal_id, redirect_uri, verifier, expires_at, used_at
		FROM oauth_states
		WHERE state = ?
	`, stateHash).Scan(&rowPrincipal, &redirectURI, &verifier, &expiresAtStr, &usedAtStr)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return consumedState{}, errs.InvalidArgument("state", "unknown OAuth state")
		}
		return consumedState{}, fmt.Errorf("accounts: lookup oauth state: %w", err)
	}

	if expectedPrincipal != "" && rowPrincipal != expectedPrincipal {
		return consumedState{}, errs.InvalidArgument("state", "OAuth state does not belong to this principal")
	}
	if usedAtStr != "" {
		return consumedState{}, errs.InvalidArgument("state", "OAuth state already used")
	}
	expiresAt := parseTime(expiresAtStr)
	if expiresAt.IsZero() || !now.Before(expiresAt) {
		return consumedState{}, errs.InvalidArgument("state", "OAuth state expired")
	}

	res, err := tx.ExecContext(ctx, `
		UPDATE oauth_states
		SET used_at = ?
		WHERE state = ? AND used_at = ''
	`, formatTime(now), stateHash)
	if err != nil {
		return consumedState{}, fmt.Errorf("accounts: mark oauth state used: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return consumedState{}, fmt.Errorf("accounts: oauth state rows affected: %w", err)
	}
	if n != 1 {
		return consumedState{}, errs.InvalidArgument("state", "OAuth state already used")
	}

	if err := tx.Commit(); err != nil {
		return consumedState{}, fmt.Errorf("accounts: commit oauth state: %w", err)
	}
	committed = true

	if redirectURI == "" {
		redirectURI = c.cfg.RedirectURI
	}
	return consumedState{
		principalID:     rowPrincipal,
		redirectURI:     redirectURI,
		requestedScopes: decodeScopes(verifier),
	}, nil
}

func (c *Connector) authorizeBaseURL() (string, error) {
	if strings.TrimSpace(c.cfg.AuthorizeBaseURL) != "" {
		return strings.TrimSpace(c.cfg.AuthorizeBaseURL), nil
	}
	// Derive from graph.DefaultBaseURL so no Meta host literal exists outside internal/meta/** (R3).
	u, err := url.Parse(graph.DefaultBaseURL)
	if err != nil {
		return "", fmt.Errorf("accounts: derive authorize base URL: %w", err)
	}
	u.Host = strings.TrimPrefix(u.Host, "graph.")
	u.Path = "/oauth/authorize"
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

func generateRandomState() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf[:]), nil
}

func hashState(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func missingScopesHint(missing []string) string {
	if len(missing) == 0 {
		return ""
	}
	return fmt.Sprintf("Missing required scopes: %s. Reconnect the account with accounts_connect and grant these permissions.", strings.Join(missing, ", "))
}

// NewCallbackHandler returns an http.Handler mounted at /oauth/meta/callback (STORY-03-04).
// It renders a plain HTML page showing the connected handle and any missing scopes,
// and never includes tokens or authorization codes.
func NewCallbackHandler(conn *Connector, principalFn func(*http.Request) string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")

		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			_, _ = w.Write([]byte("<!doctype html><html><body><h1>Method not allowed</h1></body></html>"))
			return
		}

		q := r.URL.Query()
		if oauthErr := q.Get("error"); oauthErr != "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, "<!doctype html><html><body><h1>Authorization failed</h1><p>%s</p></body></html>",
				html.EscapeString(oauthErr))
			return
		}

		state := q.Get("state")
		code := q.Get("code")
		if state == "" || code == "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("<!doctype html><html><body><h1>Invalid callback</h1><p>Missing state or code.</p></body></html>"))
			return
		}

		expectedPrincipal := ""
		if principalFn != nil {
			expectedPrincipal = principalFn(r)
		}

		res, err := conn.Callback(r.Context(), expectedPrincipal, state, code)
		if err != nil {
			status := http.StatusBadGateway
			msg := "Could not complete account connection."
			if e, ok := errs.As(err); ok && e.Code == errs.CodeInvalidArgument {
				status = http.StatusBadRequest
				msg = e.Error()
			}
			w.WriteHeader(status)
			_, _ = fmt.Fprintf(w, "<!doctype html><html><body><h1>Connection failed</h1><p>%s</p></body></html>",
				html.EscapeString(msg))
			return
		}

		var b strings.Builder
		b.WriteString("<!doctype html><html><body><h1>Connected @")
		b.WriteString(html.EscapeString(res.Account.Handle))
		b.WriteString("</h1>")
		if len(res.MissingScopes) > 0 {
			b.WriteString("<p>Warning: ")
			b.WriteString(html.EscapeString(res.Hint))
			b.WriteString("</p>")
		} else {
			b.WriteString("<p>Your Threads account is connected. You may close this window.</p>")
		}
		b.WriteString("</body></html>")

		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(b.String()))
	})
}
