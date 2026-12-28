package testkit

import (
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Claims describes the JWT claims minted by FakeIdP (STORY-11-01).
type Claims struct {
	Iss   string
	Sub   string
	Aud   []string
	Scope string
	Scp   []string
	Exp   time.Time
	Nbf   time.Time
	Iat   time.Time
	Extra map[string]any
}

type rsaKeyEntry struct {
	kid  string
	priv *rsa.PrivateKey
}

// FakeIdP is a pure-stdlib in-process OpenID Connect / JWKS test server that mints
// RS256 JWTs and supports key rotation (STORY-11-01, STORY-11-08).
type FakeIdP struct {
	URL string

	tb        testing.TB
	srv       *httptest.Server
	mu        sync.RWMutex
	keys      []rsaKeyEntry
	activeIdx int
	jwksReqs  atomic.Int64
}

// NewFakeIdP starts a plain-HTTP FakeIdP httptest server with one RS256 key (kid "k1").
func NewFakeIdP(t testing.TB) *FakeIdP {
	t.Helper()
	return newFakeIdP(t, false)
}

// NewFakeIdPTLS starts a TLS FakeIdP httptest server with one RS256 key (kid "k1").
func NewFakeIdPTLS(t testing.TB) *FakeIdP {
	t.Helper()
	return newFakeIdP(t, true)
}

func newFakeIdP(t testing.TB, useTLS bool) *FakeIdP {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("testkit.NewFakeIdP: generate RSA key: %v", err)
	}

	f := &FakeIdP{
		tb:        t,
		keys:      []rsaKeyEntry{{kid: "k1", priv: priv}},
		activeIdx: 0,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", f.handleDiscovery)
	mux.HandleFunc("GET /jwks.json", f.handleJWKS)

	if useTLS {
		f.srv = httptest.NewTLSServer(mux)
	} else {
		f.srv = httptest.NewServer(mux)
	}
	f.URL = f.srv.URL
	t.Cleanup(f.srv.Close)
	return f
}

// Client returns an *http.Client configured to talk to the FakeIdP server (including TLS trust).
func (f *FakeIdP) Client() *http.Client {
	return f.srv.Client()
}

// JWKSRequests returns the number of GET /jwks.json requests received.
func (f *FakeIdP) JWKSRequests() int {
	return int(f.jwksReqs.Load())
}

// ActiveKid returns the key ID currently used for signing.
func (f *FakeIdP) ActiveKid() string {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.keys[f.activeIdx].kid
}

// RotateKey generates a new RS256 key (k2, k3, ...), switches signing to it,
// and keeps all previously generated public keys published in /jwks.json.
func (f *FakeIdP) RotateKey() {
	f.tb.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		f.tb.Fatalf("testkit.FakeIdP.RotateKey: generate RSA key: %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	kid := fmt.Sprintf("k%d", len(f.keys)+1)
	f.keys = append(f.keys, rsaKeyEntry{kid: kid, priv: priv})
	f.activeIdx = len(f.keys) - 1
}

// Mint signs claims as a compact RS256 JWS using the active key.
func (f *FakeIdP) Mint(c Claims) string {
	f.tb.Helper()
	f.mu.RLock()
	entry := f.keys[f.activeIdx]
	f.mu.RUnlock()
	return f.signRS256(entry.kid, entry.priv, f.buildPayload(c))
}

// MintWithKid signs claims using the active key but overrides the JWS header kid (for unknown-kid tests).
func (f *FakeIdP) MintWithKid(c Claims, kid string) string {
	f.tb.Helper()
	f.mu.RLock()
	entry := f.keys[f.activeIdx]
	f.mu.RUnlock()
	return f.signRS256(kid, entry.priv, f.buildPayload(c))
}

// MintAlgNone builds an unsigned JWT with alg="none" (for negative security tests).
func (f *FakeIdP) MintAlgNone(c Claims) string {
	f.tb.Helper()
	hdr := map[string]any{"alg": "none", "typ": "JWT"}
	return encodeJWTPart(f.tb, hdr) + "." + encodeJWTPart(f.tb, f.buildPayload(c)) + "."
}

// MintHS256 signs claims with HS256 using secret (for algorithm-confusion tests).
func (f *FakeIdP) MintHS256(c Claims, secret []byte) string {
	f.tb.Helper()
	f.mu.RLock()
	kid := f.keys[f.activeIdx].kid
	f.mu.RUnlock()
	hdr := map[string]any{"alg": "HS256", "typ": "JWT", "kid": kid}
	signingInput := encodeJWTPart(f.tb, hdr) + "." + encodeJWTPart(f.tb, f.buildPayload(c))
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(signingInput))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return signingInput + "." + sig
}

// PublicKeyPEM returns the active RSA public key in PKIX PEM format (useful for alg-confusion tests).
func (f *FakeIdP) PublicKeyPEM() []byte {
	f.tb.Helper()
	f.mu.RLock()
	pub := &f.keys[f.activeIdx].priv.PublicKey
	f.mu.RUnlock()
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		f.tb.Fatalf("testkit.FakeIdP.PublicKeyPEM: %v", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
}

func (f *FakeIdP) buildPayload(c Claims) map[string]any {
	payload := make(map[string]any)
	for k, v := range c.Extra {
		payload[k] = v
	}
	iss := c.Iss
	if iss == "" {
		iss = f.URL
	}
	payload["iss"] = iss
	if c.Sub != "" {
		payload["sub"] = c.Sub
	}
	if len(c.Aud) == 1 {
		payload["aud"] = c.Aud[0]
	} else if len(c.Aud) > 1 {
		payload["aud"] = c.Aud
	}
	if c.Scope != "" {
		payload["scope"] = c.Scope
	}
	if len(c.Scp) > 0 {
		payload["scp"] = c.Scp
	}
	if !c.Exp.IsZero() {
		payload["exp"] = c.Exp.UTC().Unix()
	}
	if !c.Nbf.IsZero() {
		payload["nbf"] = c.Nbf.UTC().Unix()
	}
	if !c.Iat.IsZero() {
		payload["iat"] = c.Iat.UTC().Unix()
	}
	return payload
}

func (f *FakeIdP) signRS256(kid string, priv *rsa.PrivateKey, payload map[string]any) string {
	hdr := map[string]any{
		"alg": "RS256",
		"typ": "JWT",
		"kid": kid,
	}
	signingInput := encodeJWTPart(f.tb, hdr) + "." + encodeJWTPart(f.tb, payload)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, digest[:])
	if err != nil {
		f.tb.Fatalf("testkit.FakeIdP: sign RS256: %v", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func encodeJWTPart(t testing.TB, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("testkit.FakeIdP: marshal JWT part: %v", err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func (f *FakeIdP) handleDiscovery(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"issuer":                                f.URL,
		"jwks_uri":                              f.URL + "/jwks.json",
		"id_token_signing_alg_values_supported": []string{"RS256"},
	})
}

func (f *FakeIdP) handleJWKS(w http.ResponseWriter, _ *http.Request) {
	f.jwksReqs.Add(1)
	f.mu.RLock()
	jwks := make([]map[string]string, 0, len(f.keys))
	for _, k := range f.keys {
		pub := &k.priv.PublicKey
		jwks = append(jwks, map[string]string{
			"kty": "RSA",
			"use": "sig",
			"alg": "RS256",
			"kid": k.kid,
			"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
		})
	}
	f.mu.RUnlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"keys": jwks})
}
