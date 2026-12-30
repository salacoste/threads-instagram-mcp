package webui

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/authserver"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
)

const (
	// StudioSessionCookieName is the HttpOnly loopback session cookie set by daemon mode.
	StudioSessionCookieName = "tim_studio_sess"

	// DefaultStudioSessionTTL is the lifetime of a daemon browser Studio session (12h).
	DefaultStudioSessionTTL = 12 * time.Hour

	// DefaultBootstrapCodeTTL is the single-use lifetime of a `studio open` bootstrap code (60s).
	DefaultBootstrapCodeTTL = 60 * time.Second

	// BootstrapVaultKeyPrefix is the optional vault key prefix for cross-process bootstrap codes.
	BootstrapVaultKeyPrefix = "studio_bootstrap:"

	studioTokenBytes = 32 // 256 bits
	localPrincipalID = "local"
	maxAuthBodyBytes = 16 << 10
)

type authKind string

const (
	authKindCookie authKind = "cookie"
	authKindBearer authKind = "bearer"
)

type authContext struct {
	PrincipalID string
	Subject     string
	SessionID   string // SHA-256 hex of session cookie; non-empty ONLY for authKindCookie
	Kind        authKind
}

type authCtxKey struct{}

func withAuthContext(ctx context.Context, a authContext) context.Context {
	return context.WithValue(ctx, authCtxKey{}, a)
}

func authContextFrom(ctx context.Context) (authContext, bool) {
	if ctx == nil {
		return authContext{}, false
	}
	a, ok := ctx.Value(authCtxKey{}).(authContext)
	if !ok || strings.TrimSpace(a.PrincipalID) == "" {
		return authContext{}, false
	}
	return a, true
}

type daemonSessionRecord struct {
	hash        string
	principalID string
	createdAt   time.Time
	expiresAt   time.Time
	revoked     bool
}

type bootstrapCodeRecord struct {
	hash      string
	expiresAt time.Time
	used      bool
}

// DaemonAuthStore manages in-memory SHA-256-hashed daemon Studio sessions (12h TTL)
// and 60s single-use loopback bootstrap codes, registering every raw secret in SecretRegistry.
type DaemonAuthStore struct {
	mu           sync.Mutex
	clk          clock.Clock
	reg          *obs.SecretRegistry
	vault        *secrets.Vault
	sessionTTL   time.Duration
	bootstrapTTL time.Duration
	sessions     map[string]*daemonSessionRecord
	codes        map[string]*bootstrapCodeRecord
}

// NewDaemonAuthStore constructs a DaemonAuthStore using clk, reg, and optional vault fallback.
func NewDaemonAuthStore(clk clock.Clock, reg *obs.SecretRegistry, vault *secrets.Vault) *DaemonAuthStore {
	if clk == nil {
		clk = clock.Real{}
	}
	if reg == nil {
		reg = obs.DefaultRegistry()
	}
	return &DaemonAuthStore{
		clk:          clk,
		reg:          reg,
		vault:        vault,
		sessionTTL:   DefaultStudioSessionTTL,
		bootstrapTTL: DefaultBootstrapCodeTTL,
		sessions:     make(map[string]*daemonSessionRecord),
		codes:        make(map[string]*bootstrapCodeRecord),
	}
}

// MintBootstrapCode creates a 256-bit single-use 60s bootstrap code, stores only its SHA-256 hash,
// and registers the raw code in SecretRegistry.
func (s *DaemonAuthStore) MintBootstrapCode(ctx context.Context) (code string, expiresAt time.Time, err error) {
	if s == nil {
		return "", time.Time{}, errors.New("webui: nil daemon auth store")
	}
	raw, err := randomStudioToken()
	if err != nil {
		return "", time.Time{}, err
	}
	s.registerSecret(raw)

	now := s.now()
	expiresAt = now.Add(s.bootstrapTTL)
	hash := hashStudioToken(raw)

	s.mu.Lock()
	s.pruneLocked(now)
	s.codes[hash] = &bootstrapCodeRecord{
		hash:      hash,
		expiresAt: expiresAt,
	}
	s.mu.Unlock()

	if s.vault != nil {
		payload, mErr := json.Marshal(struct {
			ExpiresAt string `json:"expires_at"`
		}{ExpiresAt: expiresAt.UTC().Format(time.RFC3339Nano)})
		if mErr == nil {
			_ = s.vault.Put(ctx, BootstrapVaultKeyPrefix+hash, payload)
		}
	}

	return raw, expiresAt, nil
}

// ConsumeBootstrapCode validates and single-use consumes code.
func (s *DaemonAuthStore) ConsumeBootstrapCode(ctx context.Context, rawCode string) bool {
	if s == nil {
		return false
	}
	trimmed := strings.TrimSpace(rawCode)
	if trimmed == "" {
		return false
	}
	hash := hashStudioToken(trimmed)
	now := s.now()

	s.mu.Lock()
	rec, ok := s.codes[hash]
	if ok {
		valid := !rec.used &&
			subtle.ConstantTimeCompare([]byte(rec.hash), []byte(hash)) == 1 &&
			now.Before(rec.expiresAt)
		rec.used = true
		delete(s.codes, hash)
		s.mu.Unlock()
		if s.vault != nil {
			_ = s.vault.Delete(ctx, BootstrapVaultKeyPrefix+hash)
		}
		return valid
	}
	s.mu.Unlock()

	// Cross-process fallback via encrypted vault_items.
	if s.vault != nil {
		vaultKey := BootstrapVaultKeyPrefix + hash
		rawBytes, err := s.vault.Get(ctx, vaultKey)
		if err != nil {
			return false
		}
		_ = s.vault.Delete(ctx, vaultKey)
		var rec struct {
			ExpiresAt string `json:"expires_at"`
		}
		if err := json.Unmarshal(rawBytes, &rec); err != nil {
			return false
		}
		exp, err := time.Parse(time.RFC3339Nano, rec.ExpiresAt)
		if err != nil {
			return false
		}
		return now.Before(exp.UTC())
	}

	return false
}

// CreateSession mints a 256-bit daemon browser session token, registers it in SecretRegistry,
// and stores only its SHA-256 hash.
func (s *DaemonAuthStore) CreateSession(principalID string) (rawToken string, sessionHash string, expiresAt time.Time, err error) {
	if s == nil {
		return "", "", time.Time{}, errors.New("webui: nil daemon auth store")
	}
	if strings.TrimSpace(principalID) == "" {
		principalID = localPrincipalID
	}
	rawToken, err = randomStudioToken()
	if err != nil {
		return "", "", time.Time{}, err
	}
	s.registerSecret(rawToken)

	now := s.now()
	expiresAt = now.Add(s.sessionTTL)
	sessionHash = hashStudioToken(rawToken)

	s.mu.Lock()
	s.pruneLocked(now)
	s.sessions[sessionHash] = &daemonSessionRecord{
		hash:        sessionHash,
		principalID: principalID,
		createdAt:   now,
		expiresAt:   expiresAt,
	}
	s.mu.Unlock()
	return rawToken, sessionHash, expiresAt, nil
}

// LookupSession validates rawToken in constant time and returns (principalID, sessionHash, true).
func (s *DaemonAuthStore) LookupSession(rawToken string) (string, string, bool) {
	if s == nil {
		return "", "", false
	}
	trimmed := strings.TrimSpace(rawToken)
	if trimmed == "" {
		return "", "", false
	}
	hash := hashStudioToken(trimmed)
	now := s.now()

	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.sessions[hash]
	if !ok || rec == nil || rec.revoked {
		return "", "", false
	}
	if subtle.ConstantTimeCompare([]byte(rec.hash), []byte(hash)) != 1 {
		return "", "", false
	}
	if !now.Before(rec.expiresAt) {
		delete(s.sessions, hash)
		return "", "", false
	}
	return rec.principalID, hash, true
}

// SessionAlive reports whether sessionHash refers to an active, non-revoked, non-expired session.
func (s *DaemonAuthStore) SessionAlive(sessionHash string) bool {
	if s == nil || sessionHash == "" {
		return false
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.sessions[sessionHash]
	if !ok || rec == nil || rec.revoked {
		return false
	}
	return now.Before(rec.expiresAt)
}

// RevokeSession revokes a daemon session by raw token or SHA-256 hash and returns its hash.
func (s *DaemonAuthStore) RevokeSession(rawToken string) string {
	if s == nil || strings.TrimSpace(rawToken) == "" {
		return ""
	}
	hash := hashStudioToken(strings.TrimSpace(rawToken))
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec, ok := s.sessions[hash]; ok && rec != nil {
		rec.revoked = true
		delete(s.sessions, hash)
		return hash
	}
	if rec, ok := s.sessions[rawToken]; ok && rec != nil {
		rec.revoked = true
		delete(s.sessions, rawToken)
		return rawToken
	}
	return hash
}

func (s *DaemonAuthStore) now() time.Time {
	if s != nil && s.clk != nil {
		return s.clk.Now().UTC()
	}
	return clock.Real{}.Now().UTC()
}

func (s *DaemonAuthStore) registerSecret(raw string) {
	obs.DefaultRegistry().Register(raw)
	if s.reg != nil && s.reg != obs.DefaultRegistry() {
		s.reg.Register(raw)
	}
}

func (s *DaemonAuthStore) pruneLocked(now time.Time) {
	for k, rec := range s.sessions {
		if rec == nil || rec.revoked || !now.Before(rec.expiresAt) {
			delete(s.sessions, k)
		}
	}
	for k, rec := range s.codes {
		if rec == nil || rec.used || !now.Before(rec.expiresAt) {
			delete(s.codes, k)
		}
	}
}

// ComputeCSRFToken computes the deterministic HMAC-SHA256 CSRF token bound to sessionID.
func ComputeCSRFToken(key []byte, sessionID string) string {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("studio-csrf:"))
	_, _ = mac.Write([]byte(sessionID))
	return hex.EncodeToString(mac.Sum(nil))
}

// SanitizeReturnTo enforces strictly relative "/studio" return paths to prevent open redirects.
func SanitizeReturnTo(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "/studio"
	}
	if strings.ContainsAny(s, "\r\n\\") {
		return "/studio"
	}
	if !strings.HasPrefix(s, "/studio") || strings.HasPrefix(s, "//") {
		return "/studio"
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil {
		return "/studio"
	}
	if !strings.HasPrefix(u.Path, "/studio") {
		return "/studio"
	}
	return u.RequestURI()
}

func randomStudioToken() (string, error) {
	buf := make([]byte, studioTokenBytes)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", fmt.Errorf("webui: generate random token: %w", err)
	}
	tok := base64.RawURLEncoding.EncodeToString(buf)
	clear(buf)
	return tok, nil
}

func hashStudioToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func parseBearerHeader(header string) (string, bool) {
	scheme, rest, ok := strings.Cut(strings.TrimSpace(header), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	tok := strings.TrimSpace(rest)
	if tok == "" || strings.ContainsAny(tok, " \t\r\n") {
		return "", false
	}
	return tok, true
}

func isUnsafeMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func (s *Server) checkDaemonHostAndOrigin(r *http.Request) (ok bool, reason string) {
	host := strings.ToLower(strings.TrimSpace(r.Host))
	if !s.isAllowedDaemonHost(host) {
		return false, "host"
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if !s.isAllowedDaemonOrigin(origin, host) {
			return false, "origin"
		}
	}
	if err := s.cop.Check(r); err != nil {
		return false, "origin"
	}
	return true, ""
}

func (s *Server) isAllowedDaemonHost(host string) bool {
	if host == "" {
		return false
	}
	h, portStr, err := net.SplitHostPort(host)
	if err != nil {
		// Allow host without explicit port only when DaemonPort == 0 (e.g. unit test).
		if s.deps.DaemonPort > 0 {
			return false
		}
		h = strings.Trim(host, "[]")
		portStr = ""
	}
	if s.deps.DaemonPort > 0 && portStr != strconv.Itoa(s.deps.DaemonPort) {
		return false
	}
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip, pErr := netip.ParseAddr(strings.Trim(h, "[]"))
	return pErr == nil && ip.IsLoopback()
}

func (s *Server) isAllowedDaemonOrigin(origin, reqHost string) bool {
	u, err := url.Parse(origin)
	if err != nil || !strings.EqualFold(u.Scheme, "http") {
		return false
	}
	origHost := strings.ToLower(strings.TrimSpace(u.Host))
	if !s.isAllowedDaemonHost(origHost) {
		return false
	}
	if s.deps.DaemonPort == 0 && reqHost != "" {
		return origHost == reqHost || strings.HasPrefix(origHost, "127.0.0.1") || strings.HasPrefix(origHost, "localhost") || strings.HasPrefix(origHost, "[::1]")
	}
	return true
}

func (s *Server) authenticateRequest(r *http.Request) (authContext, bool) {
	if s.isDaemonMode() {
		// 1. Daemon browser cookie session.
		if c, err := r.Cookie(StudioSessionCookieName); err == nil && strings.TrimSpace(c.Value) != "" {
			if pid, sessHash, ok := s.daemonAuth.LookupSession(c.Value); ok {
				return authContext{
					PrincipalID: pid,
					Subject:     "local-daemon",
					SessionID:   sessHash,
					Kind:        authKindCookie,
				}, true
			}
		}
		// 2. Daemon Bearer header.
		if presented, ok := parseBearerHeader(r.Header.Get("Authorization")); ok {
			expected := s.resolveDaemonBearer()
			if len(expected) > 0 && subtle.ConstantTimeCompare([]byte(presented), expected) == 1 {
				return authContext{
					PrincipalID: localPrincipalID,
					Subject:     "local-daemon",
					SessionID:   "",
					Kind:        authKindBearer,
				}, true
			}
		}
		return authContext{}, false
	}

	// Remote mode:
	// 1. Built-in AS cookie session (__Host-tim_as or tim_as).
	if s.deps.Sessions != nil {
		if p, ok := s.deps.Sessions.LookupRequest(r); ok && strings.TrimSpace(p.ID) != "" {
			sessHash := hashCookieFromRequest(r, s.deps.Sessions.CookieName())
			return authContext{
				PrincipalID: p.ID,
				Subject:     p.Subject,
				SessionID:   sessHash,
				Kind:        authKindCookie,
			}, true
		}
	} else if s.deps.DB != nil {
		if p, ok := authserver.SessionFrom(r, s.deps.DB, s.clk); ok && strings.TrimSpace(p.ID) != "" {
			sessHash := hashCookieFromRequest(r, authserver.SessionCookieNameHTTPS, authserver.SessionCookieNameHTTP)
			return authContext{
				PrincipalID: p.ID,
				Subject:     p.Subject,
				SessionID:   sessHash,
				Kind:        authKindCookie,
			}, true
		}
	}

	// 2. OAuth 2.1 Bearer token (header-only).
	if s.deps.TokenVerifier != nil {
		if rawTok, ok := parseBearerHeader(r.Header.Get("Authorization")); ok {
			p, scopes, err := s.deps.TokenVerifier.Verify(r.Context(), rawTok)
			if err == nil && p.ID != "" && scopes.Has(authserver.ScopeMCP) {
				return authContext{
					PrincipalID: p.ID,
					Subject:     p.Subject,
					SessionID:   "",
					Kind:        authKindBearer,
				}, true
			}
		}
	}
	return authContext{}, false
}

func hashCookieFromRequest(r *http.Request, names ...string) string {
	for _, name := range names {
		if name == "" {
			continue
		}
		if c, err := r.Cookie(name); err == nil && strings.TrimSpace(c.Value) != "" {
			return hashStudioToken(c.Value)
		}
	}
	return ""
}

func (s *Server) verifyCSRF(ctx context.Context, r *http.Request, auth authContext) error {
	if auth.Kind != authKindCookie || !isUnsafeMethod(r.Method) {
		return nil
	}
	if err := s.cop.Check(r); err != nil {
		return errors.New("cross-origin request blocked")
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if s.isDaemonMode() {
			if !s.isAllowedDaemonOrigin(origin, strings.ToLower(strings.TrimSpace(r.Host))) {
				return errors.New("untrusted origin")
			}
		} else if s.remoteOrigin != "" && !strings.EqualFold(origin, s.remoteOrigin) {
			return errors.New("untrusted origin")
		}
	}
	csrfKey, err := s.resolveCSRFKey(ctx)
	if err != nil {
		return errors.New("csrf key unavailable")
	}
	got := strings.TrimSpace(r.Header.Get("X-CSRF-Token"))
	want := ComputeCSRFToken(csrfKey, auth.SessionID)
	if got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
		return errors.New("invalid or missing X-CSRF-Token")
	}
	return nil
}

func (s *Server) isDemoMode() bool {
	return s != nil && s.isDaemonMode() && s.deps.Features != nil && s.deps.Features["demo_mode"]
}

func (s *Server) handleAuthMode(w http.ResponseWriter, r *http.Request) {
	if s.isDaemonMode() {
		if ok, reason := s.checkDaemonHostAndOrigin(r); !ok {
			writeJSONError(w, http.StatusForbidden, "forbidden", "blocked by daemon "+reason+" guard")
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"mode":      s.normalizedMode(),
		"demo_mode": s.isDemoMode(),
	})
}

func (s *Server) handleDemoSession(w http.ResponseWriter, r *http.Request) {
	if !s.isDemoMode() {
		writeJSONError(w, http.StatusNotFound, "not_found", "demo session endpoint is only available in daemon --demo mode")
		return
	}
	if ok, reason := s.checkDaemonHostAndOrigin(r); !ok {
		writeJSONError(w, http.StatusForbidden, "forbidden", "blocked by daemon "+reason+" guard")
		return
	}

	rawSess, sessHash, expiresAt, err := s.daemonAuth.CreateSession(localPrincipalID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", "failed to create demo studio session")
		return
	}
	csrfKey, err := s.resolveCSRFKey(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", "csrf signing key unavailable")
		return
	}

	maxAge := int(s.daemonAuth.sessionTTL.Seconds())
	http.SetCookie(w, &http.Cookie{ // #nosec G124 -- loopback-only daemon HTTP cookie; Strict SameSite + HttpOnly
		Name:     StudioSessionCookieName,
		Value:    rawSess,
		Path:     "/",
		Expires:  expiresAt.UTC(),
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   false,
		SameSite: http.SameSiteStrictMode,
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"principal_id": localPrincipalID,
		"csrf_token":   ComputeCSRFToken(csrfKey, sessHash),
		"expires_at":   expiresAt.UTC().Format(time.RFC3339),
		"demo_mode":    true,
	})
}

func (s *Server) handleDaemonBootstrap(w http.ResponseWriter, r *http.Request) {
	if !s.isDaemonMode() {
		writeJSONError(w, http.StatusNotFound, "not_found", "bootstrap endpoint is only available in daemon mode")
		return
	}
	if ok, reason := s.checkDaemonHostAndOrigin(r); !ok {
		writeJSONError(w, http.StatusForbidden, "forbidden", "blocked by daemon "+reason+" guard")
		return
	}
	expected := s.resolveDaemonBearer()
	presented, ok := parseBearerHeader(r.Header.Get("Authorization"))
	if len(expected) == 0 || !ok || subtle.ConstantTimeCompare([]byte(presented), expected) != 1 {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "valid daemon bearer token required")
		return
	}
	code, expiresAt, err := s.daemonAuth.MintBootstrapCode(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", "failed to mint bootstrap code")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"code":       code,
		"expires_at": expiresAt.UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleDaemonExchange(w http.ResponseWriter, r *http.Request) {
	if !s.isDaemonMode() {
		writeJSONError(w, http.StatusNotFound, "not_found", "exchange endpoint is only available in daemon mode")
		return
	}
	if ok, reason := s.checkDaemonHostAndOrigin(r); !ok {
		writeJSONError(w, http.StatusForbidden, "forbidden", "blocked by daemon "+reason+" guard")
		return
	}

	authenticated := false
	// Method 1: Authorization: Bearer <daemon_bearer>
	if presented, ok := parseBearerHeader(r.Header.Get("Authorization")); ok {
		expected := s.resolveDaemonBearer()
		if len(expected) > 0 && subtle.ConstantTimeCompare([]byte(presented), expected) == 1 {
			authenticated = true
		}
	}

	// Method 2: Single-use 60s bootstrap code in JSON body.
	if !authenticated {
		r.Body = http.MaxBytesReader(w, r.Body, maxAuthBodyBytes)
		var body struct {
			Code string `json:"code"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err == nil && strings.TrimSpace(body.Code) != "" {
			if s.daemonAuth.ConsumeBootstrapCode(r.Context(), body.Code) {
				authenticated = true
			}
		}
	}

	if !authenticated {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "invalid or expired bootstrap credential")
		return
	}

	rawSess, sessHash, expiresAt, err := s.daemonAuth.CreateSession(localPrincipalID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", "failed to create studio session")
		return
	}
	csrfKey, err := s.resolveCSRFKey(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", "csrf signing key unavailable")
		return
	}

	maxAge := int(s.daemonAuth.sessionTTL.Seconds())
	http.SetCookie(w, &http.Cookie{ // #nosec G124 -- loopback-only daemon HTTP cookie; Strict SameSite + HttpOnly
		Name:     StudioSessionCookieName,
		Value:    rawSess,
		Path:     "/",
		Expires:  expiresAt.UTC(),
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   false,
		SameSite: http.SameSiteStrictMode,
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"principal_id": localPrincipalID,
		"csrf_token":   ComputeCSRFToken(csrfKey, sessHash),
		"expires_at":   expiresAt.UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	if err := s.verifyCSRF(r.Context(), r, auth); err != nil {
		writeJSONError(w, http.StatusForbidden, "csrf_invalid", err.Error())
		return
	}

	if s.isDaemonMode() {
		if c, err := r.Cookie(StudioSessionCookieName); err == nil && c.Value != "" {
			sessHash := s.daemonAuth.RevokeSession(c.Value)
			if s.sse != nil && sessHash != "" {
				s.sse.RevokeSession(sessHash)
			}
		}
		http.SetCookie(w, &http.Cookie{ // #nosec G124 -- clearing loopback-only daemon HTTP cookie
			Name:     StudioSessionCookieName,
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			HttpOnly: true,
			Secure:   false,
			SameSite: http.SameSiteStrictMode,
		})
	} else if s.deps.Sessions != nil {
		if c, err := r.Cookie(s.deps.Sessions.CookieName()); err == nil && c.Value != "" {
			_ = s.deps.Sessions.Revoke(r.Context(), c.Value)
			if s.sse != nil {
				s.sse.RevokeSession(hashStudioToken(c.Value))
			}
		}
		s.deps.Sessions.ClearCookie(w)
	} else if s.deps.DB != nil {
		sessStore := authserver.NewSessionStore(s.deps.DB, s.clk, s.deps.PublicURL, s.deps.Secrets)
		for _, name := range []string{authserver.SessionCookieNameHTTPS, authserver.SessionCookieNameHTTP} {
			if c, err := r.Cookie(name); err == nil && strings.TrimSpace(c.Value) != "" {
				_ = sessStore.Revoke(r.Context(), c.Value)
				if s.sse != nil {
					s.sse.RevokeSession(hashStudioToken(c.Value))
				}
				http.SetCookie(w, &http.Cookie{ // #nosec G124 -- clearing remote AS session cookie
					Name:     name,
					Value:    "",
					Path:     "/",
					MaxAge:   -1,
					HttpOnly: true,
					Secure:   name == authserver.SessionCookieNameHTTPS,
					SameSite: http.SameSiteLaxMode,
				})
			}
		}
		sessStore.ClearCookie(w)
	}

	writeJSON(w, http.StatusOK, map[string]any{"signed_out": true})
}

func (s *Server) sessionStillAlive(ctx context.Context, r *http.Request, auth authContext) bool {
	if auth.Kind != authKindCookie || auth.SessionID == "" {
		return true
	}
	if s.isDaemonMode() {
		return s.daemonAuth.SessionAlive(auth.SessionID)
	}
	if s.deps.Sessions != nil && r != nil {
		_, ok := s.deps.Sessions.LookupRequest(r.WithContext(ctx))
		return ok
	}
	if s.deps.DB != nil && r != nil {
		_, ok := authserver.SessionFrom(r.WithContext(ctx), s.deps.DB, s.clk)
		return ok
	}
	return true
}
