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

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	// SessionCookieNameHTTPS is the AS session cookie name when served over HTTPS (STORY-11-06).
	SessionCookieNameHTTPS = "__Host-tim_as"
	// SessionCookieNameHTTP is the fallback cookie name on plain-HTTP loopback tests.
	SessionCookieNameHTTP = "tim_as"

	// LoginCookieNameHTTPS is the anti-CSRF login state cookie name over HTTPS.
	LoginCookieNameHTTPS = "__Host-tim_login"
	// LoginCookieNameHTTP is the fallback anti-CSRF login state cookie name on plain HTTP.
	LoginCookieNameHTTP = "tim_login"

	// DefaultSessionTTL is the default AS session cookie lifetime (12 h, STORY-11-06).
	DefaultSessionTTL = 12 * time.Hour
	// DefaultLoginStateTTL is the pending login state lifetime (10 min, STORY-11-06).
	DefaultLoginStateTTL = 10 * time.Minute
)

// SessionCookieName returns "__Host-tim_as" for HTTPS public URLs and "tim_as" otherwise.
func SessionCookieName(publicURL string) string {
	if isHTTPSURL(publicURL) {
		return SessionCookieNameHTTPS
	}
	return SessionCookieNameHTTP
}

// LoginCookieName returns "__Host-tim_login" for HTTPS public URLs and "tim_login" otherwise.
func LoginCookieName(publicURL string) string {
	if isHTTPSURL(publicURL) {
		return LoginCookieNameHTTPS
	}
	return LoginCookieNameHTTP
}

// Session represents an authenticated AS browser session.
type Session struct {
	Principal Principal
	CreatedAt time.Time
	ExpiresAt time.Time
}

// SessionLookup resolves the authenticated AS session from an incoming HTTP request.
// EPIC-12 approval pages depend on this interface to bind web approvals to the logged-in principal.
type SessionLookup interface {
	LookupRequest(r *http.Request) (Principal, bool)
}

// SessionOption configures a SessionStore.
type SessionOption func(*SessionStore)

// WithSessionTTL overrides DefaultSessionTTL (12 h).
func WithSessionTTL(d time.Duration) SessionOption {
	return func(s *SessionStore) {
		if d > 0 {
			s.ttl = d
		}
	}
}

// WithSessionRand overrides the entropy source used to mint opaque session tokens.
func WithSessionRand(r io.Reader) SessionOption {
	return func(s *SessionStore) {
		if r != nil {
			s.rand = r
		}
	}
}

// SessionStore manages opaque, SHA-256-hashed HTTP-only AS sessions in SQLite as_sessions.
type SessionStore struct {
	db      *store.DB
	clk     clock.Clock
	isHTTPS bool
	reg     *obs.SecretRegistry
	ttl     time.Duration
	rand    io.Reader
}

var _ SessionLookup = (*SessionStore)(nil)

// NewSessionStore constructs a SessionStore backed by db.
func NewSessionStore(db *store.DB, clk clock.Clock, publicURL string, reg *obs.SecretRegistry, opts ...SessionOption) *SessionStore {
	if clk == nil {
		clk = clock.Real{}
	}
	if reg == nil {
		reg = obs.DefaultRegistry()
	}
	s := &SessionStore{
		db:      db,
		clk:     clk,
		isHTTPS: isHTTPSURL(publicURL),
		reg:     reg,
		ttl:     DefaultSessionTTL,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// CookieName returns the session cookie name used by this store.
func (s *SessionStore) CookieName() string {
	if s.isHTTPS {
		return SessionCookieNameHTTPS
	}
	return SessionCookieNameHTTP
}

// Create mints a 256-bit opaque session token for p, registers it in SecretRegistry,
// and stores only sha256(token) in as_sessions.
func (s *SessionStore) Create(ctx context.Context, p Principal) (rawToken string, expiresAt time.Time, err error) {
	if s == nil || s.db == nil {
		return "", time.Time{}, errors.New("authserver: nil session store")
	}
	if strings.TrimSpace(p.ID) == "" {
		return "", time.Time{}, errors.New("authserver: principal ID is required for session")
	}

	rawToken, err = randomToken(s.rand, oauthSecretBytes)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("authserver: generate session token: %w", err)
	}
	if s.reg != nil {
		s.reg.Register(rawToken)
	}

	now := s.clk.Now().UTC()
	expiresAt = now.Add(s.ttl)
	_, err = s.db.SQL().ExecContext(ctx, `
		INSERT INTO as_sessions (session_hash, principal_id, subject, created_at, expires_at, revoked_at)
		VALUES (?, ?, ?, ?, ?, '')
	`, sha256Hex(rawToken), p.ID, p.Subject, formatTime(now), formatTime(expiresAt))
	if err != nil {
		return "", time.Time{}, fmt.Errorf("authserver: persist session: %w", err)
	}
	return rawToken, expiresAt, nil
}

// SetCookie writes the HttpOnly SameSite=Lax AS session cookie onto w.
func (s *SessionStore) SetCookie(w http.ResponseWriter, rawToken string, expiresAt time.Time) {
	if s == nil || w == nil {
		return
	}
	maxAge := int(s.ttl.Seconds())
	if !expiresAt.IsZero() {
		if d := expiresAt.Sub(s.clk.Now().UTC()); d > 0 {
			maxAge = int(d.Seconds())
		}
	}
	http.SetCookie(w, &http.Cookie{ // #nosec G124 -- Secure=true on HTTPS public URLs; false only for loopback HTTP tests
		Name:     s.CookieName(),
		Value:    rawToken,
		Path:     "/",
		Expires:  expiresAt.UTC(),
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   s.isHTTPS,
		SameSite: http.SameSiteLaxMode,
	})
}

// ClearCookie expires the AS session cookie in the browser.
func (s *SessionStore) ClearCookie(w http.ResponseWriter) {
	if s == nil || w == nil {
		return
	}
	http.SetCookie(w, &http.Cookie{ // #nosec G124 -- Secure=true on HTTPS public URLs; false only for loopback HTTP tests
		Name:     s.CookieName(),
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.isHTTPS,
		SameSite: http.SameSiteLaxMode,
	})
}

// LookupToken validates rawToken against as_sessions in constant time.
func (s *SessionStore) LookupToken(ctx context.Context, rawToken string) (Session, bool) {
	if s == nil || s.db == nil || strings.TrimSpace(rawToken) == "" {
		return Session{}, false
	}
	return lookupSessionToken(ctx, s.db, s.clk, rawToken)
}

// LookupRequest extracts the AS session cookie from r and validates it against as_sessions.
func (s *SessionStore) LookupRequest(r *http.Request) (Principal, bool) {
	if s == nil || r == nil {
		return Principal{}, false
	}
	c, err := r.Cookie(s.CookieName())
	if err != nil || strings.TrimSpace(c.Value) == "" {
		return Principal{}, false
	}
	sess, ok := s.LookupToken(r.Context(), c.Value)
	if !ok {
		return Principal{}, false
	}
	return sess.Principal, true
}

// Revoke marks the session identified by rawToken as revoked.
func (s *SessionStore) Revoke(ctx context.Context, rawToken string) error {
	if s == nil || s.db == nil || strings.TrimSpace(rawToken) == "" {
		return nil
	}
	_, err := s.db.SQL().ExecContext(ctx, `
		UPDATE as_sessions
		SET revoked_at = ?
		WHERE session_hash = ? AND revoked_at = ''
	`, formatTime(s.clk.Now().UTC()), sha256Hex(rawToken))
	return err
}

// SessionFrom resolves the authenticated AS session cookie (__Host-tim_as or tim_as) on r
// directly against db using clk (STORY-11-06 / STORY-12-02).
func SessionFrom(r *http.Request, db *store.DB, clk clock.Clock) (Principal, bool) {
	if r == nil || db == nil {
		return Principal{}, false
	}
	if clk == nil {
		clk = clock.Real{}
	}
	for _, name := range []string{SessionCookieNameHTTPS, SessionCookieNameHTTP} {
		c, err := r.Cookie(name)
		if err != nil || strings.TrimSpace(c.Value) == "" {
			continue
		}
		if sess, ok := lookupSessionToken(r.Context(), db, clk, c.Value); ok {
			return sess.Principal, true
		}
	}
	return Principal{}, false
}

func lookupSessionToken(ctx context.Context, db *store.DB, clk clock.Clock, rawToken string) (Session, bool) {
	hash := sha256Hex(rawToken)
	var (
		storedHash  string
		principalID string
		subject     string
		createdStr  string
		expiresStr  string
		revokedStr  string
	)
	err := db.SQL().QueryRowContext(ctx, `
		SELECT session_hash, principal_id, subject, created_at, expires_at, revoked_at
		FROM as_sessions
		WHERE session_hash = ?
	`, hash).Scan(&storedHash, &principalID, &subject, &createdStr, &expiresStr, &revokedStr)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return Session{}, false
		}
		return Session{}, false
	}
	if subtle.ConstantTimeCompare([]byte(storedHash), []byte(hash)) != 1 {
		return Session{}, false
	}
	if revokedStr != "" || principalID == "" {
		return Session{}, false
	}
	expiresAt := parseTime(expiresStr)
	if expiresAt.IsZero() || !clk.Now().UTC().Before(expiresAt) {
		return Session{}, false
	}
	return Session{
		Principal: Principal{ID: principalID, Subject: subject},
		CreatedAt: parseTime(createdStr),
		ExpiresAt: expiresAt,
	}, true
}
