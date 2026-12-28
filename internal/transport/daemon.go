package transport

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
)

const (
	// DaemonBearerVaultKey is the vault_items.name under which the local-daemon bearer token is sealed.
	DaemonBearerVaultKey = "daemon_bearer"

	// DefaultDaemonPort is the default loopback port for local-daemon mode.
	DefaultDaemonPort = 8765

	daemonBearerBytes = 32 // 256 bits -> 43 base64url characters
)

// DaemonGuardConfig configures DaemonGuard (STORY-11-09 / FR-085 AC1, AC2).
type DaemonGuardConfig struct {
	Port   int
	Token  string        // static bearer token; used when Bearer is nil
	Bearer func() []byte // optional dynamic token supplier (e.g. for live rotation)
}

// DaemonGuard wraps next with strict local-daemon security checks (STORY-11-09):
//  1. Host header must be 127.0.0.1:<port> or localhost:<port> (DNS rebinding guard -> 403 reason "host").
//  2. Origin header (when present) must be http://127.0.0.1:<port> or http://localhost:<port>, AND
//     http.CrossOriginProtection blocks Sec-Fetch-Site: cross-site even without Origin (-> 403 reason "origin").
//     Requests with no Origin and no cross-site Sec-Fetch-Site header are allowed if the bearer is valid.
//  3. Authorization: Bearer <token> must match the configured token in constant time (-> 401 reason "bearer").
func DaemonGuard(cfg DaemonGuardConfig, next http.Handler) http.Handler {
	port := cfg.Port
	if port <= 0 {
		port = DefaultDaemonPort
	}
	portStr := strconv.Itoa(port)
	allowedHosts := map[string]struct{}{
		"127.0.0.1:" + portStr: {},
		"localhost:" + portStr: {},
	}
	allowedOrigins := map[string]struct{}{
		"http://127.0.0.1:" + portStr: {},
		"http://localhost:" + portStr: {},
	}

	cop := http.NewCrossOriginProtection()
	_ = cop.AddTrustedOrigin("http://127.0.0.1:" + portStr)
	_ = cop.AddTrustedOrigin("http://localhost:" + portStr)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 1. Strict Host check (DNS rebinding protection).
		host := strings.ToLower(strings.TrimSpace(r.Host))
		if _, ok := allowedHosts[host]; !ok {
			writeDaemonError(w, http.StatusForbidden, "forbidden", "host")
			return
		}

		// 2. Origin allowlist + Go stdlib CrossOriginProtection (Sec-Fetch-Site: cross-site).
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
			if _, ok := allowedOrigins[strings.ToLower(origin)]; !ok {
				writeDaemonError(w, http.StatusForbidden, "forbidden", "origin")
				return
			}
		}
		if err := cop.Check(r); err != nil {
			writeDaemonError(w, http.StatusForbidden, "forbidden", "origin")
			return
		}

		// 3. Constant-time Bearer token check.
		expected := cfg.resolveToken()
		presented, ok := parseDaemonBearer(r.Header.Get("Authorization"))
		if len(expected) == 0 || !ok || subtle.ConstantTimeCompare([]byte(presented), expected) != 1 {
			writeDaemonError(w, http.StatusUnauthorized, "unauthorized", "bearer")
			return
		}

		if next != nil {
			next.ServeHTTP(w, r)
		}
	})
}

// DaemonGuardMiddleware returns a middleware constructor wrapping DaemonGuard.
func DaemonGuardMiddleware(cfg DaemonGuardConfig) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return DaemonGuard(cfg, next)
	}
}

func (c DaemonGuardConfig) resolveToken() []byte {
	if c.Bearer != nil {
		return c.Bearer()
	}
	if c.Token == "" {
		return nil
	}
	return []byte(c.Token)
}

func parseDaemonBearer(header string) (string, bool) {
	if header == "" {
		return "", false
	}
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

func writeDaemonError(w http.ResponseWriter, status int, errCode, reason string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error":  errCode,
		"reason": reason,
	})
}

// ValidateDaemonBind verifies that bindAddr refers strictly to a loopback host
// (127.0.0.1, localhost, or ::1). Any other bind address is refused (STORY-11-09 AC1).
func ValidateDaemonBind(bindAddr string) error {
	trimmed := strings.TrimSpace(bindAddr)
	if trimmed == "" {
		return nil
	}
	host := trimmed
	if h, _, err := net.SplitHostPort(trimmed); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.IsLoopback() {
		return fmt.Errorf("daemon mode binds loopback only (got %q)", bindAddr)
	}
	return nil
}

// LoadOrCreateDaemonToken loads the 256-bit local-daemon bearer token from vault under
// DaemonBearerVaultKey ("daemon_bearer"), generating and storing one on first run,
// and registers it in reg (or obs.DefaultRegistry() when reg is nil) so it can never leak to logs.
func LoadOrCreateDaemonToken(ctx context.Context, vault *secrets.Vault, reg *obs.SecretRegistry) (string, error) {
	if vault == nil {
		return "", errors.New("transport: nil vault")
	}
	if reg == nil {
		reg = obs.DefaultRegistry()
	}

	raw, err := vault.Get(ctx, DaemonBearerVaultKey)
	if err == nil {
		tok := string(raw)
		clear(raw)
		if tok != "" {
			reg.Register(tok)
			return tok, nil
		}
	} else if !errors.Is(err, secrets.ErrNotFound) {
		return "", fmt.Errorf("transport: load daemon bearer: %w", err)
	}

	return RotateDaemonToken(ctx, vault, reg)
}

// RotateDaemonToken generates a fresh 256-bit (43-char base64url) bearer token,
// seals it in vault under DaemonBearerVaultKey, and registers it in reg.
func RotateDaemonToken(ctx context.Context, vault *secrets.Vault, reg *obs.SecretRegistry) (string, error) {
	if vault == nil {
		return "", errors.New("transport: nil vault")
	}
	if reg == nil {
		reg = obs.DefaultRegistry()
	}

	buf := make([]byte, daemonBearerBytes)
	defer clear(buf)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("transport: generate daemon bearer: %w", err)
	}
	tok := base64.RawURLEncoding.EncodeToString(buf)
	reg.Register(tok)

	plain := []byte(tok)
	defer clear(plain)
	if err := vault.Put(ctx, DaemonBearerVaultKey, plain); err != nil {
		return "", fmt.Errorf("transport: store daemon bearer: %w", err)
	}
	return tok, nil
}
