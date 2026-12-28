package authserver

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	// ScopeMCP is the required OAuth scope to call /mcp in remote mode.
	ScopeMCP = "mcp"
)

var (
	// ErrInvalidToken indicates a missing, unknown, expired, revoked, or wrong-audience token.
	ErrInvalidToken = errors.New("authserver: invalid token")
	// ErrInsufficientScope indicates a valid token that lacks the required "mcp" scope.
	ErrInsufficientScope = errors.New("authserver: insufficient scope")
)

// Principal identifies an authenticated caller attached to a request context by RSMiddleware.
type Principal struct {
	ID      string
	Subject string
}

// Scopes is a list of granted OAuth scopes.
type Scopes []string

// Has reports whether s contains target (exact match).
func (s Scopes) Has(target string) bool {
	for _, sc := range s {
		if sc == target {
			return true
		}
	}
	return false
}

// ParseScopes splits a space-delimited OAuth scope string into Scopes.
func ParseScopes(raw string) Scopes {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return nil
	}
	return Scopes(fields)
}

// TokenVerifier validates a raw Bearer token and returns the bound Principal and granted Scopes.
type TokenVerifier interface {
	Verify(ctx context.Context, rawToken string) (Principal, Scopes, error)
}

type principalCtxKey struct{}

// WithPrincipal attaches p to ctx.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalCtxKey{}, p)
}

// PrincipalFrom extracts the Principal attached by RSMiddleware from ctx.
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	if ctx == nil {
		return Principal{}, false
	}
	p, ok := ctx.Value(principalCtxKey{}).(Principal)
	if !ok || p.ID == "" {
		return Principal{}, false
	}
	return p, true
}

// PrincipalIDFrom extracts the Principal.ID from ctx.
func PrincipalIDFrom(ctx context.Context) (string, bool) {
	p, ok := PrincipalFrom(ctx)
	if !ok {
		return "", false
	}
	return p.ID, true
}

type opaqueVerifier struct {
	db       *store.DB
	clk      clock.Clock
	resource string
	reg      *obs.SecretRegistry
}

// NewOpaqueVerifier returns a TokenVerifier backed by the SQLite oauth_tokens table.
// Only sha256(token) hashes are queried and compared in constant time (STORY-11-02).
func NewOpaqueVerifier(db *store.DB, clk clock.Clock, resource string, reg *obs.SecretRegistry) TokenVerifier {
	if clk == nil {
		clk = clock.Real{}
	}
	if reg == nil {
		reg = obs.DefaultRegistry()
	}
	return &opaqueVerifier{
		db:       db,
		clk:      clk,
		resource: strings.TrimSpace(resource),
		reg:      reg,
	}
}

func (v *opaqueVerifier) Verify(ctx context.Context, rawToken string) (Principal, Scopes, error) {
	if v == nil || v.db == nil || strings.TrimSpace(rawToken) == "" {
		return Principal{}, nil, ErrInvalidToken
	}

	tokenHash := sha256Hex(rawToken)
	var (
		storedHash  string
		resource    string
		scopeStr    string
		expiresAtS  string
		principalID string
		kind        string
		revokedAtS  string
		subject     string
	)
	err := v.db.SQL().QueryRowContext(ctx, `
		SELECT t.token_hash, t.resource, t.scope, t.expires_at, t.principal_id,
		       t.kind, t.revoked_at, COALESCE(p.subject, '')
		FROM oauth_tokens t
		LEFT JOIN principals p ON p.id = t.principal_id
		WHERE t.token_hash = ?
	`, tokenHash).Scan(
		&storedHash, &resource, &scopeStr, &expiresAtS, &principalID,
		&kind, &revokedAtS, &subject,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Principal{}, nil, ErrInvalidToken
		}
		return Principal{}, nil, fmt.Errorf("authserver: verify token: %w", err)
	}

	if subtle.ConstantTimeCompare([]byte(storedHash), []byte(tokenHash)) != 1 {
		return Principal{}, nil, ErrInvalidToken
	}
	if kind != "" && kind != "access" {
		return Principal{}, nil, ErrInvalidToken
	}
	if revokedAtS != "" {
		return Principal{}, nil, ErrInvalidToken
	}
	if v.resource != "" && resource != v.resource {
		return Principal{}, nil, ErrInvalidToken
	}
	expiresAt := parseTime(expiresAtS)
	if expiresAt.IsZero() || !v.clk.Now().UTC().Before(expiresAt) {
		return Principal{}, nil, ErrInvalidToken
	}
	if principalID == "" {
		return Principal{}, nil, ErrInvalidToken
	}

	if v.reg != nil {
		v.reg.Register(rawToken)
	}
	return Principal{ID: principalID, Subject: subject}, ParseScopes(scopeStr), nil
}

// RSMiddleware enforces OAuth 2.1 Bearer authentication on protected endpoints such as /mcp
// for all HTTP methods (GET, POST, DELETE, etc.) (STORY-11-02 / FR-081 AC1, AC2 / NFR-SEC-5).
//   - Query parameter ?access_token= is never accepted (header-only Bearer).
//   - Missing Authorization header -> 401 with WWW-Authenticate: Bearer resource_metadata="<prmURL>".
//   - Invalid/expired/revoked/wrong-audience token -> 401 with error="invalid_token" and resource_metadata.
//   - Valid token missing scope "mcp" -> 403 with error="insufficient_scope", scope="mcp", resource_metadata.
//   - Valid token with scope "mcp" -> attaches Principal via WithPrincipal(ctx, p) and delegates to next.
func RSMiddleware(verifier TokenVerifier, prmURL string, next http.Handler) http.Handler {
	prm := strings.TrimSpace(prmURL)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Header-only Bearer; reject query-string tokens (NFR-SEC-5).
		rawAuth := r.Header.Get("Authorization")
		if strings.TrimSpace(rawAuth) == "" {
			writeRSUnauthorized(w, prm, "")
			return
		}
		rawToken, ok := parseBearerToken(rawAuth)
		if !ok || verifier == nil {
			writeRSUnauthorized(w, prm, "invalid_token")
			return
		}

		principal, scopes, err := verifier.Verify(r.Context(), rawToken)
		if err != nil {
			if errors.Is(err, ErrInsufficientScope) {
				writeRSInsufficientScope(w, prm)
				return
			}
			writeRSUnauthorized(w, prm, "invalid_token")
			return
		}
		if !scopes.Has(ScopeMCP) {
			writeRSInsufficientScope(w, prm)
			return
		}

		ctx := WithPrincipal(r.Context(), principal)
		if next != nil {
			next.ServeHTTP(w, r.WithContext(ctx))
		}
	})
}

// RSMiddlewareFunc returns a middleware constructor wrapping RSMiddleware.
func RSMiddlewareFunc(verifier TokenVerifier, prmURL string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return RSMiddleware(verifier, prmURL, next)
	}
}

func parseBearerToken(header string) (string, bool) {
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

func writeRSUnauthorized(w http.ResponseWriter, prmURL, oauthErr string) {
	var hdr string
	switch {
	case oauthErr != "" && prmURL != "":
		hdr = fmt.Sprintf(`Bearer error="%s", resource_metadata="%s"`, oauthErr, prmURL)
	case oauthErr != "":
		hdr = fmt.Sprintf(`Bearer error="%s"`, oauthErr)
	case prmURL != "":
		hdr = fmt.Sprintf(`Bearer resource_metadata="%s"`, prmURL)
	default:
		hdr = "Bearer"
	}
	w.Header().Set("WWW-Authenticate", hdr)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusUnauthorized)
}

func writeRSInsufficientScope(w http.ResponseWriter, prmURL string) {
	hdr := fmt.Sprintf(`Bearer error="insufficient_scope", scope="%s"`, ScopeMCP)
	if prmURL != "" {
		hdr = fmt.Sprintf(`Bearer error="insufficient_scope", scope="%s", resource_metadata="%s"`, ScopeMCP, prmURL)
	}
	w.Header().Set("WWW-Authenticate", hdr)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusForbidden)
}

// PRMDocument is the RFC 9728 OAuth 2.0 Protected Resource Metadata document.
type PRMDocument struct {
	Resource               string   `json:"resource"`
	AuthorizationServers   []string `json:"authorization_servers"`
	ScopesSupported        []string `json:"scopes_supported"`
	BearerMethodsSupported []string `json:"bearer_methods_supported"`
}

// PRMHandler serves /.well-known/oauth-protected-resource (RFC 9728, STORY-11-02 AC4).
// If authServers is empty, it defaults to [publicURL] (built-in AS mode).
func PRMHandler(publicURL string, authServers []string) http.Handler {
	base := normalizePublicURL(publicURL)
	servers := make([]string, 0, max(1, len(authServers)))
	for _, s := range authServers {
		if trimmed := normalizePublicURL(s); trimmed != "" {
			servers = append(servers, trimmed)
		}
	}
	if len(servers) == 0 && base != "" {
		servers = []string{base}
	}

	doc := PRMDocument{
		Resource:               ResourceURL(base),
		AuthorizationServers:   servers,
		ScopesSupported:        []string{ScopeMCP},
		BearerMethodsSupported: []string{"header"},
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
