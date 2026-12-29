package authserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	// AuthCodeTTL is the single-use authorization code lifetime (60 s, STORY-11-03).
	AuthCodeTTL = 60 * time.Second
	// AccessTokenTTL is the opaque access token lifetime (1 h, FR-080 AC3).
	AccessTokenTTL = time.Hour
	// RefreshFamilyTTL is the absolute refresh token family lifetime (30 d, STORY-11-04).
	RefreshFamilyTTL = 30 * 24 * time.Hour

	oauthSecretBytes = 32 // 256-bit codes and tokens
)

// FamilyID identifies a refresh-token rotation family.
type FamilyID string

// PendingAuthz captures a validated /authorize request while the user completes login.
type PendingAuthz struct {
	ClientID    string
	RedirectURI string
	State       string
	Challenge   string
	Resource    string
	Scope       string
}

// Authenticator performs principal login during /authorize (e.g. ThreadsAuthenticator).
type Authenticator interface {
	Begin(w http.ResponseWriter, r *http.Request, pending PendingAuthz)
	Complete(r *http.Request) (Principal, PendingAuthz, error)
}

// Config configures the OAuth 2.1 Authorization Server.
type Config struct {
	PublicURL          string
	DB                 *store.DB
	Clock              clock.Clock
	IDs                idgen.IDGen
	Auth               Authenticator
	Clients            ClientResolver
	Audit              *audit.Log
	Registry           *obs.SecretRegistry
	Metrics            obs.Metrics
	Rand               io.Reader // optional; defaults to crypto/rand.Reader
	DCRDisabled        bool
	StatelessDCR       bool
	StatelessDCRSecret []byte
	StatelessDCRTTL    time.Duration
}

// Server is the OAuth 2.1 Authorization Server (STORY-11-03..11-06, STORY-30-04).
type Server struct {
	publicURL          string
	resourceURL        string
	db                 *store.DB
	clk                clock.Clock
	ids                idgen.IDGen
	auth               Authenticator
	clients            ClientResolver
	audit              *audit.Log
	reg                *obs.SecretRegistry
	metrics            obs.Metrics
	rand               io.Reader
	dcrDisabled        bool
	dcrLimiter         *dcrRateLimiter
	statelessDCR       bool
	statelessDCRSecret []byte
	statelessDCRTTL    time.Duration
}

// New constructs an OAuth 2.1 Authorization Server.
func New(cfg Config) *Server {
	clk := cfg.Clock
	if clk == nil {
		clk = clock.Real{}
	}
	ids := cfg.IDs
	if ids == nil {
		ids = idgen.NewULID(clk, nil)
	}
	reg := cfg.Registry
	if reg == nil {
		reg = obs.DefaultRegistry()
	}
	metrics := cfg.Metrics
	if metrics == nil {
		metrics = obs.NopMetrics()
	}
	pub := normalizePublicURL(cfg.PublicURL)

	var sdcrSecret []byte
	sdcrTTL := cfg.StatelessDCRTTL
	if cfg.StatelessDCR {
		if len(cfg.StatelessDCRSecret) > 0 {
			sdcrSecret = append([]byte(nil), cfg.StatelessDCRSecret...)
		} else {
			sdcrSecret = newStatelessDCRSecret(cfg.Rand)
		}
		if sdcrTTL <= 0 {
			sdcrTTL = DefaultStatelessDCRTTL
		}
	}

	clients := cfg.Clients
	if clients == nil && (cfg.DB != nil || cfg.StatelessDCR) {
		var opts []ClientResolverOption
		if cfg.StatelessDCR {
			opts = append(opts, WithStatelessDCR(sdcrSecret, clk))
		}
		clients = NewClientResolver(nil, cfg.DB, opts...)
	} else if cfg.StatelessDCR && clients != nil {
		clients = &statelessDCRWrapper{
			secret:   sdcrSecret,
			clk:      clk,
			fallback: clients,
		}
	}

	return &Server{
		publicURL:          pub,
		resourceURL:        ResourceURL(pub),
		db:                 cfg.DB,
		clk:                clk,
		ids:                ids,
		auth:               cfg.Auth,
		clients:            clients,
		audit:              cfg.Audit,
		reg:                reg,
		metrics:            metrics,
		rand:               cfg.Rand,
		dcrDisabled:        cfg.DCRDisabled,
		dcrLimiter:         newDCRRateLimiter(),
		statelessDCR:       cfg.StatelessDCR,
		statelessDCRSecret: sdcrSecret,
		statelessDCRTTL:    sdcrTTL,
	}
}

// PublicURL returns the normalized issuer / public URL of the AS.
func (s *Server) PublicURL() string { return s.publicURL }

// Routes mounts the OAuth 2.1 AS endpoints on mux.
func (s *Server) Routes(mux *http.ServeMux) {
	if mux == nil {
		return
	}
	mux.Handle("/.well-known/oauth-authorization-server", s.MetadataHandler())
	mux.Handle("/authorize", s.AuthorizeHandler())
	mux.Handle("/token", s.TokenHandler())
	if !s.dcrDisabled {
		mux.Handle("/register", s.RegisterHandler())
	}
}

// ASMetadataDocument is the RFC 8414 Authorization Server Metadata JSON document.
type ASMetadataDocument struct {
	Issuer                                     string   `json:"issuer"`
	AuthorizationEndpoint                      string   `json:"authorization_endpoint"`
	TokenEndpoint                              string   `json:"token_endpoint"`
	RegistrationEndpoint                       string   `json:"registration_endpoint,omitempty"`
	ResponseTypesSupported                     []string `json:"response_types_supported"`
	GrantTypesSupported                        []string `json:"grant_types_supported"`
	CodeChallengeMethodsSupported              []string `json:"code_challenge_methods_supported"`
	TokenEndpointAuthMethodsSupported          []string `json:"token_endpoint_auth_methods_supported"`
	AuthorizationResponseIssParameterSupported bool     `json:"authorization_response_iss_parameter_supported"`
	ClientIDMetadataDocumentSupported          bool     `json:"client_id_metadata_document_supported"`
	ScopesSupported                            []string `json:"scopes_supported"`
}

// MetadataHandler serves GET /.well-known/oauth-authorization-server (RFC 8414, STORY-11-03 AC1).
func (s *Server) MetadataHandler() http.Handler {
	doc := ASMetadataDocument{
		Issuer:                                     s.publicURL,
		AuthorizationEndpoint:                      s.publicURL + "/authorize",
		TokenEndpoint:                              s.publicURL + "/token",
		ResponseTypesSupported:                     []string{"code"},
		GrantTypesSupported:                        []string{"authorization_code", "refresh_token"},
		CodeChallengeMethodsSupported:              []string{"S256"},
		TokenEndpointAuthMethodsSupported:          []string{"none"},
		AuthorizationResponseIssParameterSupported: true,
		ClientIDMetadataDocumentSupported:          true,
		ScopesSupported:                            []string{ScopeMCP},
	}
	if !s.dcrDisabled {
		doc.RegistrationEndpoint = s.publicURL + "/register"
	}
	payload, _ := json.Marshal(doc)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(payload)
		}
	})
}

type writeTracker struct {
	http.ResponseWriter
	wrote bool
}

func (w *writeTracker) WriteHeader(code int) {
	w.wrote = true
	w.ResponseWriter.WriteHeader(code)
}

func (w *writeTracker) Write(p []byte) (int, error) {
	w.wrote = true
	return w.ResponseWriter.Write(p)
}

// AuthorizeHandler serves GET /authorize (STORY-11-03 AC2, AC3, AC4, AC8).
func (s *Server) AuthorizeHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeHTMLError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET required")
			return
		}

		q := r.URL.Query()
		clientID := q.Get("client_id")
		redirectURI := q.Get("redirect_uri")
		responseType := q.Get("response_type")
		challenge := q.Get("code_challenge")
		challengeMethod := q.Get("code_challenge_method")
		resource := q.Get("resource")
		state := q.Get("state")
		scope := strings.TrimSpace(q.Get("scope"))

		// 1. Resolve client_id; invalid/unknown client -> 400 HTML, never redirect (RFC 6749 §4.1.2.1).
		if clientID == "" || s.clients == nil {
			s.metrics.AuthEvent("authorize", "invalid_client")
			writeHTMLError(w, http.StatusBadRequest, "invalid_client", "unknown or missing client_id")
			return
		}
		client, err := s.clients.Resolve(r.Context(), clientID)
		if err != nil {
			reason := ClientErrorReason(err)
			s.metrics.AuthEvent("authorize", reason)
			writeHTMLError(w, http.StatusBadRequest, reason, "client metadata validation failed")
			return
		}

		// 2. Verify exact redirect_uri match; mismatch -> 400 HTML, never redirect.
		if !client.HasRedirectURI(redirectURI) {
			s.metrics.AuthEvent("authorize", "invalid_redirect_uri")
			writeHTMLError(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect_uri is not registered for this client")
			return
		}

		// 3. Validate protocol parameters; errors redirect to verified redirect_uri with state + iss (RFC 9207).
		if responseType != "code" {
			s.metrics.AuthEvent("authorize", "unsupported_response_type")
			s.redirectError(w, r, redirectURI, "invalid_request", "response_type must be code", state)
			return
		}
		if challenge == "" || challengeMethod != "S256" {
			s.metrics.AuthEvent("authorize", "invalid_pkce")
			s.redirectError(w, r, redirectURI, "invalid_request", "PKCE S256 code_challenge is required", state)
			return
		}
		if resource == "" || resource != s.resourceURL {
			s.metrics.AuthEvent("authorize", "invalid_target")
			s.redirectError(w, r, redirectURI, "invalid_target", "resource parameter must match this protected resource", state)
			return
		}

		if scope == "" {
			scope = ScopeMCP
		}
		pending := PendingAuthz{
			ClientID:    client.ID,
			RedirectURI: redirectURI,
			State:       state,
			Challenge:   challenge,
			Resource:    resource,
			Scope:       scope,
		}

		if s.auth == nil {
			s.redirectError(w, r, redirectURI, "server_error", "no authenticator configured", state)
			return
		}

		tracker := &writeTracker{ResponseWriter: w}
		s.auth.Begin(tracker, r, pending)
		if tracker.wrote {
			return
		}

		// Synchronous authenticator (e.g. test stub): complete immediately.
		principal, completedPending, err := s.auth.Complete(r)
		if err != nil {
			s.handleAuthError(w, r, pending, err)
			return
		}
		if completedPending.RedirectURI == "" {
			completedPending = pending
		}
		s.FinishAuthorize(w, r, principal, completedPending)
	})
}

// FinishAuthorize issues a 60-second single-use authorization code for (principal, pending)
// and redirects the user-agent to pending.RedirectURI with code, state, and iss (RFC 9207).
func (s *Server) FinishAuthorize(w http.ResponseWriter, r *http.Request, principal Principal, pending PendingAuthz) {
	rawCode, err := s.IssueAuthorizationCode(r.Context(), principal, pending)
	if err != nil {
		s.metrics.AuthEvent("authorize", "server_error")
		s.redirectError(w, r, pending.RedirectURI, "server_error", "failed to issue authorization code", pending.State)
		return
	}
	s.metrics.AuthEvent("authorize", "ok")
	s.redirectCode(w, r, pending.RedirectURI, rawCode, pending.State)
}

// HandleAuthCallback completes an asynchronous Authenticator callback and redirects the
// user-agent with either the authorization code or an OAuth error.
func (s *Server) HandleAuthCallback(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil {
		writeHTMLError(w, http.StatusInternalServerError, "server_error", "no authenticator configured")
		return
	}
	principal, pending, err := s.auth.Complete(r)
	if err != nil {
		s.handleAuthError(w, r, pending, err)
		return
	}
	s.FinishAuthorize(w, r, principal, pending)
}

func (s *Server) handleAuthError(w http.ResponseWriter, r *http.Request, pending PendingAuthz, err error) {
	var cbErr *AuthCallbackError
	if errors.As(err, &cbErr) {
		status := cbErr.Status
		if status == 0 {
			status = http.StatusBadRequest
		}
		writeHTMLError(w, status, cbErr.Reason, cbErr.Message)
		return
	}
	var redirErr *AuthRedirectError
	if errors.As(err, &redirErr) && pending.RedirectURI != "" {
		s.redirectError(w, r, pending.RedirectURI, redirErr.Code, redirErr.Description, pending.State)
		return
	}
	if pending.RedirectURI != "" {
		s.redirectError(w, r, pending.RedirectURI, "server_error", "authentication failed", pending.State)
		return
	}
	writeHTMLError(w, http.StatusBadRequest, "invalid_request", "authentication failed")
}

// IssueAuthorizationCode creates a 256-bit single-use authorization code (TTL 60 s),
// registers it in SecretRegistry, and persists only its SHA-256 hash in oauth_codes.
func (s *Server) IssueAuthorizationCode(ctx context.Context, principal Principal, pending PendingAuthz) (string, error) {
	if s.db == nil {
		return "", errors.New("authserver: nil db")
	}
	if strings.TrimSpace(principal.ID) == "" {
		return "", errors.New("authserver: principal ID is required")
	}
	rawCode, err := randomToken(s.rand, oauthSecretBytes)
	if err != nil {
		return "", fmt.Errorf("authserver: generate code: %w", err)
	}
	if s.reg != nil {
		s.reg.Register(rawCode)
	}

	now := s.clk.Now().UTC()
	expiresAt := now.Add(AuthCodeTTL)
	scope := strings.TrimSpace(pending.Scope)
	if scope == "" {
		scope = ScopeMCP
	}

	_, err = s.db.SQL().ExecContext(ctx, `
		INSERT INTO oauth_codes (
			code_hash, resource, scope, expires_at, principal_id,
			client_id, redirect_uri, code_challenge, family_id, used_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, '', '')
	`,
		sha256Hex(rawCode),
		pending.Resource,
		scope,
		formatTime(expiresAt),
		principal.ID,
		pending.ClientID,
		pending.RedirectURI,
		pending.Challenge,
	)
	if err != nil {
		return "", fmt.Errorf("authserver: persist code: %w", err)
	}
	return rawCode, nil
}

// TokenHandler serves POST /token for grant_type=authorization_code and grant_type=refresh_token
// (STORY-11-03 AC5..AC7, STORY-11-04 AC1..AC6).
func (s *Server) TokenHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")

		if r.Method != http.MethodPost {
			writeOAuthJSONError(w, http.StatusMethodNotAllowed, "invalid_request", "POST required")
			return
		}
		if err := r.ParseForm(); err != nil {
			writeOAuthJSONError(w, http.StatusBadRequest, "invalid_request", "invalid form body")
			return
		}

		// Public clients only: reject client_secret (STORY-11-03).
		if r.PostForm.Get("client_secret") != "" {
			s.metrics.AuthEvent("token", "invalid_client")
			writeOAuthJSONError(w, http.StatusBadRequest, "invalid_client", "public clients must not send client_secret")
			return
		}

		switch r.PostForm.Get("grant_type") {
		case "authorization_code":
			s.handleAuthorizationCodeGrant(w, r)
		case "refresh_token":
			s.handleRefreshTokenGrant(w, r)
		default:
			s.metrics.AuthEvent("token", "unsupported_grant_type")
			writeOAuthJSONError(w, http.StatusBadRequest, "unsupported_grant_type", "supported grant_type values: authorization_code, refresh_token")
		}
	})
}

func (s *Server) handleAuthorizationCodeGrant(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rawCode := r.PostForm.Get("code")
	clientID := r.PostForm.Get("client_id")
	redirectURI := r.PostForm.Get("redirect_uri")
	verifier := r.PostForm.Get("code_verifier")
	resource := r.PostForm.Get("resource")

	if rawCode == "" || clientID == "" || redirectURI == "" || verifier == "" {
		s.metrics.AuthEvent("token", "invalid_request")
		writeOAuthJSONError(w, http.StatusBadRequest, "invalid_request", "code, client_id, redirect_uri, and code_verifier are required")
		return
	}
	if s.statelessDCR && strings.HasPrefix(clientID, StatelessDCRPrefix) {
		client, err := s.clients.Resolve(ctx, clientID)
		if err != nil {
			s.metrics.AuthEvent("token", "invalid_client")
			writeOAuthJSONError(w, http.StatusBadRequest, "invalid_client", "stateless client_id verification failed")
			return
		}
		if !client.HasRedirectURI(redirectURI) {
			s.metrics.AuthEvent("token", "invalid_redirect_uri")
			writeOAuthJSONError(w, http.StatusBadRequest, "invalid_grant", "redirect_uri is not registered for this client")
			return
		}
	}
	if s.db == nil {
		writeOAuthJSONError(w, http.StatusInternalServerError, "server_error", "database unavailable")
		return
	}

	codeHash := sha256Hex(rawCode)
	now := s.clk.Now().UTC()

	tx, err := s.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		writeOAuthJSONError(w, http.StatusInternalServerError, "server_error", "transaction failed")
		return
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	var (
		rowResource    string
		rowScope       string
		rowExpiresStr  string
		rowPrincipalID string
		rowClientID    string
		rowRedirectURI string
		rowChallenge   string
		rowFamilyID    string
		rowUsedAt      string
	)
	err = tx.QueryRowContext(ctx, `
		SELECT resource, scope, expires_at, principal_id, client_id, redirect_uri, code_challenge, family_id, used_at
		FROM oauth_codes
		WHERE code_hash = ?
	`, codeHash).Scan(
		&rowResource, &rowScope, &rowExpiresStr, &rowPrincipalID,
		&rowClientID, &rowRedirectURI, &rowChallenge, &rowFamilyID, &rowUsedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			s.metrics.AuthEvent("token", "invalid_grant")
			writeOAuthJSONError(w, http.StatusBadRequest, "invalid_grant", "unknown authorization code")
			return
		}
		writeOAuthJSONError(w, http.StatusInternalServerError, "server_error", "code lookup failed")
		return
	}

	// Code reuse revokes every token issued from it (RFC 6749 §4.1.2, STORY-11-03 AC7).
	if rowUsedAt != "" {
		if rowFamilyID != "" {
			_, _ = tx.ExecContext(ctx, `
				UPDATE oauth_tokens SET revoked_at = ?, revoked_reason = 'code_reuse' WHERE family_id = ? AND revoked_at = ''
			`, formatTime(now), rowFamilyID)
			if err := tx.Commit(); err == nil {
				committed = true
			}
		}
		s.metrics.AuthEvent("token", "code_reuse")
		writeOAuthJSONError(w, http.StatusBadRequest, "invalid_grant", "authorization code already used")
		return
	}

	expiresAt := parseTime(rowExpiresStr)
	if expiresAt.IsZero() || !now.Before(expiresAt) {
		s.metrics.AuthEvent("token", "expired_code")
		writeOAuthJSONError(w, http.StatusBadRequest, "invalid_grant", "authorization code expired")
		return
	}
	if clientID != rowClientID || redirectURI != rowRedirectURI {
		s.metrics.AuthEvent("token", "client_mismatch")
		writeOAuthJSONError(w, http.StatusBadRequest, "invalid_grant", "client_id or redirect_uri mismatch")
		return
	}
	if !VerifyS256(verifier, rowChallenge) {
		s.metrics.AuthEvent("token", "pkce_mismatch")
		writeOAuthJSONError(w, http.StatusBadRequest, "invalid_grant", "PKCE verification failed")
		return
	}
	if resource != rowResource {
		s.metrics.AuthEvent("token", "invalid_target")
		writeOAuthJSONError(w, http.StatusBadRequest, "invalid_target", "resource mismatch")
		return
	}

	familyID := s.ids.New("fam")
	res, err := tx.ExecContext(ctx, `
		UPDATE oauth_codes
		SET used_at = ?, family_id = ?
		WHERE code_hash = ? AND used_at = ''
	`, formatTime(now), familyID, codeHash)
	if err != nil {
		writeOAuthJSONError(w, http.StatusInternalServerError, "server_error", "failed to mark code used")
		return
	}
	n, err := res.RowsAffected()
	if err != nil || n != 1 {
		s.metrics.AuthEvent("token", "code_reuse")
		writeOAuthJSONError(w, http.StatusBadRequest, "invalid_grant", "authorization code already used")
		return
	}

	accessTok, refreshTok, err := s.mintTokenPairTx(ctx, tx, mintParams{
		principalID:     rowPrincipalID,
		clientID:        rowClientID,
		resource:        rowResource,
		scope:           rowScope,
		familyID:        familyID,
		now:             now,
		familyExpiresAt: now.Add(RefreshFamilyTTL),
	})
	if err != nil {
		writeOAuthJSONError(w, http.StatusInternalServerError, "server_error", "failed to issue tokens")
		return
	}

	if err := tx.Commit(); err != nil {
		writeOAuthJSONError(w, http.StatusInternalServerError, "server_error", "commit failed")
		return
	}
	committed = true

	s.metrics.AuthEvent("token", "ok")
	writeTokenResponse(w, accessTok, refreshTok, rowScope, int(AccessTokenTTL.Seconds()))
}

func (s *Server) handleRefreshTokenGrant(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rawRefresh := r.PostForm.Get("refresh_token")
	clientID := r.PostForm.Get("client_id")
	resource := r.PostForm.Get("resource")

	if rawRefresh == "" || clientID == "" {
		s.metrics.AuthEvent("refresh", "invalid_request")
		writeOAuthJSONError(w, http.StatusBadRequest, "invalid_request", "refresh_token and client_id are required")
		return
	}
	if s.statelessDCR && strings.HasPrefix(clientID, StatelessDCRPrefix) {
		if _, err := s.clients.Resolve(ctx, clientID); err != nil {
			s.metrics.AuthEvent("refresh", "invalid_client")
			writeOAuthJSONError(w, http.StatusBadRequest, "invalid_client", "stateless client_id verification failed")
			return
		}
	}
	if s.db == nil {
		writeOAuthJSONError(w, http.StatusInternalServerError, "server_error", "database unavailable")
		return
	}

	refreshHash := sha256Hex(rawRefresh)
	now := s.clk.Now().UTC()

	tx, err := s.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		writeOAuthJSONError(w, http.StatusInternalServerError, "server_error", "transaction failed")
		return
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	var (
		rowResource        string
		rowScope           string
		rowExpiresStr      string
		rowPrincipalID     string
		rowClientID        string
		rowFamilyID        string
		rowFamilyExpiryStr string
		rowUsedAt          string
		rowRotatedAt       string
		rowRevokedAt       string
	)
	err = tx.QueryRowContext(ctx, `
		SELECT resource, scope, expires_at, principal_id, client_id, family_id, family_expires_at, used_at, rotated_at, revoked_at
		FROM oauth_tokens
		WHERE token_hash = ? AND kind = 'refresh'
	`, refreshHash).Scan(
		&rowResource, &rowScope, &rowExpiresStr, &rowPrincipalID,
		&rowClientID, &rowFamilyID, &rowFamilyExpiryStr, &rowUsedAt, &rowRotatedAt, &rowRevokedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			s.metrics.AuthEvent("refresh", "invalid_grant")
			writeOAuthJSONError(w, http.StatusBadRequest, "invalid_grant", "unknown refresh token")
			return
		}
		writeOAuthJSONError(w, http.StatusInternalServerError, "server_error", "refresh lookup failed")
		return
	}

	// Client mismatch does NOT revoke the family (STORY-11-04 AC4).
	if clientID != rowClientID {
		s.metrics.AuthEvent("refresh", "client_mismatch")
		writeOAuthJSONError(w, http.StatusBadRequest, "invalid_grant", "client_id mismatch")
		return
	}
	if resource != "" && resource != rowResource {
		s.metrics.AuthEvent("refresh", "invalid_target")
		writeOAuthJSONError(w, http.StatusBadRequest, "invalid_target", "resource mismatch")
		return
	}
	if rowRevokedAt != "" {
		s.metrics.AuthEvent("refresh", "revoked")
		writeOAuthJSONError(w, http.StatusBadRequest, "invalid_grant", "refresh token revoked")
		return
	}

	// Presenting an already-rotated or already-used refresh token revokes the entire token family (STORY-11-04 AC2..3, STORY-30-04).
	if rowRotatedAt != "" || rowUsedAt != "" {
		if err := s.revokeFamilyTx(ctx, tx, rowFamilyID, now, "refresh_replay"); err != nil {
			writeOAuthJSONError(w, http.StatusInternalServerError, "server_error", "revocation failed")
			return
		}
		if err := tx.Commit(); err != nil {
			writeOAuthJSONError(w, http.StatusInternalServerError, "server_error", "revocation commit failed")
			return
		}
		committed = true
		s.emitRefreshReplayAudit(ctx, rowPrincipalID, rowFamilyID)
		s.metrics.AuthEvent("refresh", "reuse_revoked")
		writeOAuthJSONError(w, http.StatusBadRequest, "invalid_grant", "refresh token reuse detected; token family revoked")
		return
	}

	expiresAt := parseTime(rowExpiresStr)
	familyExpiresAt := parseTime(rowFamilyExpiryStr)
	if familyExpiresAt.IsZero() {
		familyExpiresAt = expiresAt
	}
	if expiresAt.IsZero() || !now.Before(expiresAt) || !now.Before(familyExpiresAt) {
		s.metrics.AuthEvent("refresh", "expired")
		writeOAuthJSONError(w, http.StatusBadRequest, "invalid_grant", "refresh token expired")
		return
	}

	// Single atomic CAS on used_at and rotated_at being empty (STORY-11-04, STORY-30-04).
	nowStr := formatTime(now)
	res, err := tx.ExecContext(ctx, `
		UPDATE oauth_tokens
		SET used_at = ?, rotated_at = ?
		WHERE token_hash = ? AND kind = 'refresh' AND used_at = '' AND rotated_at = '' AND revoked_at = ''
	`, nowStr, nowStr, refreshHash)
	if err != nil {
		writeOAuthJSONError(w, http.StatusInternalServerError, "server_error", "rotation update failed")
		return
	}
	n, err := res.RowsAffected()
	if err != nil {
		writeOAuthJSONError(w, http.StatusInternalServerError, "server_error", "rotation rows affected failed")
		return
	}
	if n != 1 {
		// Concurrent reuse lost the CAS: revoke the entire family (including the winner's new tokens).
		if err := s.revokeFamilyTx(ctx, tx, rowFamilyID, now, "refresh_replay"); err == nil {
			if err := tx.Commit(); err == nil {
				committed = true
			}
		}
		s.emitRefreshReplayAudit(ctx, rowPrincipalID, rowFamilyID)
		s.metrics.AuthEvent("refresh", "reuse_revoked")
		writeOAuthJSONError(w, http.StatusBadRequest, "invalid_grant", "refresh token reuse detected; token family revoked")
		return
	}

	accessTok, refreshTok, err := s.mintTokenPairTx(ctx, tx, mintParams{
		principalID:     rowPrincipalID,
		clientID:        rowClientID,
		resource:        rowResource,
		scope:           rowScope,
		familyID:        rowFamilyID,
		now:             now,
		familyExpiresAt: familyExpiresAt,
	})
	if err != nil {
		writeOAuthJSONError(w, http.StatusInternalServerError, "server_error", "failed to rotate tokens")
		return
	}

	if err := tx.Commit(); err != nil {
		writeOAuthJSONError(w, http.StatusInternalServerError, "server_error", "commit failed")
		return
	}
	committed = true

	s.metrics.AuthEvent("refresh", "ok")
	writeTokenResponse(w, accessTok, refreshTok, rowScope, int(AccessTokenTTL.Seconds()))
}

type mintParams struct {
	principalID     string
	clientID        string
	resource        string
	scope           string
	familyID        string
	now             time.Time
	familyExpiresAt time.Time
}

func (s *Server) mintTokenPairTx(ctx context.Context, tx *sql.Tx, p mintParams) (accessTok, refreshTok string, err error) {
	accessTok, err = randomToken(s.rand, oauthSecretBytes)
	if err != nil {
		return "", "", err
	}
	refreshTok, err = randomToken(s.rand, oauthSecretBytes)
	if err != nil {
		return "", "", err
	}
	if s.reg != nil {
		s.reg.Register(accessTok)
		s.reg.Register(refreshTok)
	}

	accessExp := p.now.Add(AccessTokenTTL)
	refreshExp := p.familyExpiresAt
	if refreshExp.IsZero() {
		refreshExp = p.now.Add(RefreshFamilyTTL)
	}
	scope := strings.TrimSpace(p.scope)
	if scope == "" {
		scope = ScopeMCP
	}

	const insertQ = `
		INSERT INTO oauth_tokens (
			token_hash, resource, scope, expires_at, principal_id,
			kind, client_id, family_id, family_expires_at, used_at, revoked_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, '', '')
	`
	if _, err := tx.ExecContext(ctx, insertQ,
		sha256Hex(accessTok), p.resource, scope, formatTime(accessExp), p.principalID,
		"access", p.clientID, p.familyID, formatTime(refreshExp),
	); err != nil {
		return "", "", fmt.Errorf("authserver: insert access token: %w", err)
	}
	if _, err := tx.ExecContext(ctx, insertQ,
		sha256Hex(refreshTok), p.resource, scope, formatTime(refreshExp), p.principalID,
		"refresh", p.clientID, p.familyID, formatTime(refreshExp),
	); err != nil {
		return "", "", fmt.Errorf("authserver: insert refresh token: %w", err)
	}
	return accessTok, refreshTok, nil
}

// RevokeFamily revokes every access and refresh token in familyID (STORY-11-04).
func (s *Server) RevokeFamily(ctx context.Context, familyID FamilyID, reason string) error {
	if s == nil || s.db == nil || strings.TrimSpace(string(familyID)) == "" {
		return nil
	}
	now := s.clk.Now().UTC()
	var principalID string
	_ = s.db.SQL().QueryRowContext(ctx, `
		SELECT principal_id FROM oauth_tokens WHERE family_id = ? LIMIT 1
	`, string(familyID)).Scan(&principalID)

	_, err := s.db.SQL().ExecContext(ctx, `
		UPDATE oauth_tokens
		SET revoked_at = ?, revoked_reason = ?
		WHERE family_id = ? AND revoked_at = ''
	`, formatTime(now), reason, string(familyID))
	if err != nil {
		return fmt.Errorf("authserver: revoke family %q: %w", familyID, err)
	}

	if s.audit != nil && reason != "" {
		action := "oauth.family_revoked"
		if reason == "refresh_reuse" || reason == "refresh_replay" {
			action = "oauth_refresh_replay"
		}
		_, _ = s.audit.Append(ctx, audit.Entry{
			PrincipalID: principalID,
			Actor:       "authserver",
			Action:      action,
			Target:      string(familyID),
			Detail: map[string]any{
				"family_id": string(familyID),
				"reason":    reason,
			},
		})
	}
	return nil
}

func (s *Server) revokeFamilyTx(ctx context.Context, tx *sql.Tx, familyID string, now time.Time, reason string) error {
	if familyID == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, `
		UPDATE oauth_tokens
		SET revoked_at = ?, revoked_reason = ?
		WHERE family_id = ? AND revoked_at = ''
	`, formatTime(now), reason, familyID)
	return err
}

func (s *Server) emitRefreshReplayAudit(ctx context.Context, principalID, familyID string) {
	if s.audit == nil {
		return
	}
	_, _ = s.audit.Append(ctx, audit.Entry{
		PrincipalID: principalID,
		Actor:       "authserver",
		Action:      "oauth_refresh_replay",
		Target:      familyID,
		Detail: map[string]any{
			"family_id": familyID,
			"reason":    "refresh_replay",
		},
	})
}

func (s *Server) redirectCode(w http.ResponseWriter, r *http.Request, redirectURI, code, state string) {
	u, err := url.Parse(redirectURI)
	if err != nil {
		writeHTMLError(w, http.StatusBadRequest, "invalid_redirect_uri", "malformed redirect_uri")
		return
	}
	q := u.Query()
	q.Set("code", code)
	if state != "" {
		q.Set("state", state)
	}
	q.Set("iss", s.publicURL)
	u.RawQuery = q.Encode()
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, u.String(), http.StatusFound) // #nosec G710 -- redirect_uri pre-validated against registered client redirect_uris
}

func (s *Server) redirectError(w http.ResponseWriter, r *http.Request, redirectURI, oauthErr, desc, state string) {
	u, err := url.Parse(redirectURI)
	if err != nil {
		writeHTMLError(w, http.StatusBadRequest, oauthErr, desc)
		return
	}
	q := u.Query()
	q.Set("error", oauthErr)
	if desc != "" {
		q.Set("error_description", desc)
	}
	if state != "" {
		q.Set("state", state)
	}
	q.Set("iss", s.publicURL)
	u.RawQuery = q.Encode()
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, u.String(), http.StatusFound) // #nosec G710 -- redirect_uri pre-validated against registered client redirect_uris
}

func writeTokenResponse(w http.ResponseWriter, accessTok, refreshTok, scope string, expiresIn int) {
	if scope == "" {
		scope = ScopeMCP
	}
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token":  accessTok,
		"token_type":    "Bearer",
		"expires_in":    expiresIn,
		"refresh_token": refreshTok,
		"scope":         scope,
	})
}

func writeOAuthJSONError(w http.ResponseWriter, status int, code, desc string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error":             code,
		"error_description": desc,
	})
}

func writeHTMLError(w http.ResponseWriter, status int, reason, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w,
		"<!doctype html><html><body><h1>Authorization error</h1><p data-reason=%q>%s: %s</p></body></html>",
		reason, html.EscapeString(reason), html.EscapeString(msg),
	)
}
