// Package authserver implements the OAuth 2.1 Authorization Server, Protected Resource
// Metadata (RFC 9728), Resource Server bearer middleware, CIMD/DCR client resolution,
// Threads OAuth login federation, AS sessions, and External IdP JWKS JWT verification (EPIC-11).
package authserver

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
)

// RemoteStartupConfig holds the startup parameters validated by ValidateRemoteStartup.
type RemoteStartupConfig struct {
	Mode                   string
	PublicURL              string
	AllowInsecurePublicURL bool // test-only flag allowing http:// on loopback in L5 tests
}

// ValidateRemoteStartup enforces remote-mode startup invariants (STORY-11-02 / FR-010 AC4):
//   - public_url must be set and use https:// (unless AllowInsecurePublicURL is true for tests).
//   - A working KEK must be available from kek.
//
// For non-remote modes ("local", "daemon"), ValidateRemoteStartup returns nil.
func ValidateRemoteStartup(ctx context.Context, cfg RemoteStartupConfig, kek secrets.KEKProvider) error {
	if cfg.Mode != "remote" {
		return nil
	}

	rawURL := strings.TrimSpace(cfg.PublicURL)
	if rawURL == "" {
		return errors.New("public-url is required in remote mode")
	}

	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("public-url is invalid in remote mode: %q", rawURL)
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "https":
		// valid
	case "http":
		if !cfg.AllowInsecurePublicURL {
			return errors.New("public-url must use https in remote mode")
		}
	default:
		return fmt.Errorf("public-url must use https in remote mode (got scheme %q)", u.Scheme)
	}

	if kek == nil {
		return errors.New("KEK is required in remote mode")
	}
	_, key, err := kek.KEK(ctx)
	if err != nil {
		return fmt.Errorf("KEK is required in remote mode: %w", err)
	}
	clear(key)
	return nil
}

// ResourceURL returns the canonical MCP protected resource identifier ("<publicURL>/mcp").
func ResourceURL(publicURL string) string {
	return strings.TrimRight(strings.TrimSpace(publicURL), "/") + "/mcp"
}

// PRMURL returns the RFC 9728 Protected Resource Metadata URL for publicURL.
func PRMURL(publicURL string) string {
	return strings.TrimRight(strings.TrimSpace(publicURL), "/") + "/.well-known/oauth-protected-resource"
}

func normalizePublicURL(publicURL string) string {
	return strings.TrimRight(strings.TrimSpace(publicURL), "/")
}

func isHTTPSURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && u != nil && strings.EqualFold(u.Scheme, "https")
}

func sha256Hex(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func randomToken(r io.Reader, nBytes int) (string, error) {
	if r == nil {
		r = rand.Reader
	}
	buf := make([]byte, nBytes)
	defer clear(buf)
	if _, err := io.ReadFull(r, buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC()
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC()
	}
	return time.Time{}
}
