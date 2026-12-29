package authserver

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
)

const (
	dcrMaxBodyBytes   = 16 * 1024
	dcrMaxPerIPPerHr  = 10
	dcrRateWindow     = time.Hour
	dcrClientIDBytes  = 16 // 128 bits -> 32 hex chars

	// StatelessDCRPrefix identifies compact HMAC-SHA256 self-verifying DCR client IDs (STORY-30-04).
	StatelessDCRPrefix = "sdcr1."
	// DefaultStatelessDCRTTL is the default lifetime of a stateless DCR client_id token.
	DefaultStatelessDCRTTL = 30 * 24 * time.Hour
	statelessDCRSecretSize = 32
)

type statelessDCRPayload struct {
	RedirectURIs []string `json:"r"`
	ClientName   string   `json:"n,omitempty"`
	IssuedAt     int64    `json:"iat"`
	ExpiresAt    int64    `json:"exp"`
}

// IssueStatelessDCRClientID mints a compact, self-verifying HMAC-SHA256 signed client_id
// of the form "sdcr1.<base64url(payload)>.<base64url(mac)>" without any database persistence.
func IssueStatelessDCRClientID(secret []byte, redirectURIs []string, clientName string, now time.Time, ttl time.Duration) (string, time.Time, error) {
	if len(secret) == 0 {
		return "", time.Time{}, errors.New("authserver: stateless DCR secret is empty")
	}
	if len(redirectURIs) == 0 {
		return "", time.Time{}, errors.New("authserver: redirect_uris must be non-empty")
	}
	for _, uri := range redirectURIs {
		if err := ValidateRedirectURI(uri); err != nil {
			return "", time.Time{}, err
		}
	}
	if ttl <= 0 {
		ttl = DefaultStatelessDCRTTL
	}
	issuedAt := now.UTC()
	expiresAt := issuedAt.Add(ttl)

	payloadBytes, err := json.Marshal(statelessDCRPayload{
		RedirectURIs: redirectURIs,
		ClientName:   clientName,
		IssuedAt:     issuedAt.Unix(),
		ExpiresAt:    expiresAt.Unix(),
	})
	if err != nil {
		return "", time.Time{}, err
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(payloadBytes)
	signingInput := StatelessDCRPrefix + payloadB64
	mac := computeStatelessDCRMAC(secret, signingInput)
	macB64 := base64.RawURLEncoding.EncodeToString(mac)
	return signingInput + "." + macB64, expiresAt, nil
}

// VerifyStatelessDCRClientID verifies the HMAC-SHA256 signature (constant-time), expiry,
// and redirect_uris of a stateless DCR client_id token.
func VerifyStatelessDCRClientID(secret []byte, clientID string, now time.Time) (Client, error) {
	if len(secret) == 0 || !strings.HasPrefix(clientID, StatelessDCRPrefix) {
		return Client{}, ErrClientNotFound
	}
	rest := strings.TrimPrefix(clientID, StatelessDCRPrefix)
	dot := strings.IndexByte(rest, '.')
	if dot <= 0 || dot == len(rest)-1 || strings.IndexByte(rest[dot+1:], '.') != -1 {
		return Client{}, ErrClientNotFound
	}
	payloadB64 := rest[:dot]
	macB64 := rest[dot+1:]

	gotMAC, err := base64.RawURLEncoding.DecodeString(macB64)
	if err != nil || len(gotMAC) != sha256.Size {
		return Client{}, ErrClientNotFound
	}
	expectedMAC := computeStatelessDCRMAC(secret, StatelessDCRPrefix+payloadB64)
	if !hmac.Equal(gotMAC, expectedMAC) {
		return Client{}, ErrClientNotFound
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(payloadB64)
	if err != nil {
		return Client{}, ErrClientMetadataInvalid
	}
	var p statelessDCRPayload
	if err := json.Unmarshal(payloadBytes, &p); err != nil {
		return Client{}, ErrClientMetadataInvalid
	}
	if p.ExpiresAt <= 0 || now.UTC().Unix() >= p.ExpiresAt {
		return Client{}, ErrClientNotFound
	}
	if len(p.RedirectURIs) == 0 {
		return Client{}, ErrClientMetadataInvalid
	}
	for _, uri := range p.RedirectURIs {
		if err := ValidateRedirectURI(uri); err != nil {
			return Client{}, ErrClientMetadataInvalid
		}
	}

	return Client{
		ID:           clientID,
		Kind:         ClientKindStatelessDCR,
		Name:         p.ClientName,
		RedirectURIs: p.RedirectURIs,
	}, nil
}

func computeStatelessDCRMAC(secret []byte, signingInput string) []byte {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(signingInput))
	return mac.Sum(nil)
}

func newStatelessDCRSecret(rng io.Reader) []byte {
	if rng == nil {
		rng = rand.Reader
	}
	buf := make([]byte, statelessDCRSecretSize)
	_, _ = io.ReadFull(rng, buf)
	return buf
}

type dcrRateLimiter struct {
	mu      sync.Mutex
	buckets map[string][]time.Time
}

func newDCRRateLimiter() *dcrRateLimiter {
	return &dcrRateLimiter{
		buckets: make(map[string][]time.Time),
	}
}

func (l *dcrRateLimiter) allow(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := now.Add(-dcrRateWindow)
	prev := l.buckets[ip]
	kept := prev[:0]
	for _, ts := range prev {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= dcrMaxPerIPPerHr {
		l.buckets[ip] = kept
		return false
	}
	l.buckets[ip] = append(kept, now)
	return true
}

// RegisterHandler serves legacy RFC 7591 Dynamic Client Registration (POST /register)
// for public clients only, with 10 registrations per source IP per hour (STORY-11-05 AC6, AC7).
func (s *Server) RegisterHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")

		if r.Method != http.MethodPost {
			writeOAuthJSONError(w, http.StatusMethodNotAllowed, "invalid_request", "POST required")
			return
		}

		now := s.clk.Now().UTC()
		sourceIP := clientSourceIP(r)
		if !s.dcrLimiter.allow(sourceIP, now) {
			writeOAuthJSONError(w, http.StatusTooManyRequests, "rate_limited", "too many client registrations")
			return
		}

		body, err := io.ReadAll(io.LimitReader(r.Body, dcrMaxBodyBytes+1))
		if err != nil {
			writeOAuthJSONError(w, http.StatusBadRequest, "invalid_client_metadata", "unable to read body")
			return
		}
		if len(body) > dcrMaxBodyBytes {
			writeOAuthJSONError(w, http.StatusBadRequest, "invalid_client_metadata", "registration payload too large")
			return
		}

		var req struct {
			RedirectURIs            []string `json:"redirect_uris"`
			ClientName              string   `json:"client_name"`
			TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			writeOAuthJSONError(w, http.StatusBadRequest, "invalid_client_metadata", "malformed JSON")
			return
		}

		if req.TokenEndpointAuthMethod != "" && req.TokenEndpointAuthMethod != "none" {
			writeOAuthJSONError(w, http.StatusBadRequest, "invalid_client_metadata", "only public clients (token_endpoint_auth_method=none) are supported")
			return
		}
		if len(req.RedirectURIs) == 0 {
			writeOAuthJSONError(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect_uris must be non-empty")
			return
		}
		for _, uri := range req.RedirectURIs {
			if err := ValidateRedirectURI(uri); err != nil {
				writeOAuthJSONError(w, http.StatusBadRequest, "invalid_redirect_uri", err.Error())
				return
			}
		}

		if s.statelessDCR {
			clientID, expiresAt, err := IssueStatelessDCRClientID(
				s.statelessDCRSecret,
				req.RedirectURIs,
				req.ClientName,
				now,
				s.statelessDCRTTL,
			)
			if err != nil {
				writeOAuthJSONError(w, http.StatusInternalServerError, "server_error", "failed to issue stateless client_id")
				return
			}
			resp := map[string]any{
				"client_id":                  clientID,
				"client_id_issued_at":        now.Unix(),
				"client_id_expires_at":       expiresAt.Unix(),
				"redirect_uris":              req.RedirectURIs,
				"client_name":                req.ClientName,
				"token_endpoint_auth_method": "none",
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(resp)
			return
		}

		clientID, err := s.newDCRClientID()
		if err != nil {
			writeOAuthJSONError(w, http.StatusInternalServerError, "server_error", "failed to generate client_id")
			return
		}

		rec := clientMetaRecord{
			ClientID:                clientID,
			ClientName:              req.ClientName,
			RedirectURIs:            req.RedirectURIs,
			TokenEndpointAuthMethod: "none",
		}
		metaBytes, err := json.Marshal(rec)
		if err != nil {
			writeOAuthJSONError(w, http.StatusInternalServerError, "server_error", "failed to encode client metadata")
			return
		}

		if s.db != nil {
			if _, err := s.db.SQL().ExecContext(r.Context(), `
				INSERT INTO oauth_clients (client_id, kind, metadata_json, fetched_at, expires_at)
				VALUES (?, ?, ?, ?, '')
			`, clientID, ClientKindDCR, string(metaBytes), formatTime(now)); err != nil {
				writeOAuthJSONError(w, http.StatusInternalServerError, "server_error", "failed to persist client")
				return
			}
		}

		if s.audit != nil {
			_, _ = s.audit.Append(r.Context(), audit.Entry{
				Action: "oauth.dcr_registered",
				Target: clientID,
				Detail: map[string]any{
					"client_name": req.ClientName,
				},
			})
		}

		resp := map[string]any{
			"client_id":                  clientID,
			"client_id_issued_at":        now.Unix(),
			"redirect_uris":              req.RedirectURIs,
			"client_name":                req.ClientName,
			"token_endpoint_auth_method": "none",
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(resp)
	})
}

func (s *Server) newDCRClientID() (string, error) {
	if s.ids != nil && s.rand == nil {
		// Use crypto/rand for 128-bit unpredictable DCR client_id per STORY-11-05 Scope.
		var buf [dcrClientIDBytes]byte
		if _, err := rand.Read(buf[:]); err != nil {
			return "", err
		}
		return "dcr_" + hex.EncodeToString(buf[:]), nil
	}
	rng := s.rand
	if rng == nil {
		rng = rand.Reader
	}
	var buf [dcrClientIDBytes]byte
	if _, err := io.ReadFull(rng, buf[:]); err != nil {
		return "", err
	}
	return "dcr_" + hex.EncodeToString(buf[:]), nil
}

func clientSourceIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	if r.RemoteAddr != "" {
		return strings.TrimSpace(r.RemoteAddr)
	}
	return "unknown"
}
