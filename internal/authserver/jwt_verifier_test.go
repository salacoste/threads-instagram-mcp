package authserver_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/authserver"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-11-08-1
// FR-083 AC1
func TestJWTVerifier_AcceptsAndRejects(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	idp := testkit.NewFakeIdP(t)

	const audience = "https://srv.example/mcp"
	verifier := authserver.NewJWTVerifier(authserver.JWTConfig{
		Issuer:   idp.URL,
		JWKSURL:  idp.URL + "/jwks.json",
		Audience: audience,
		HTTP:     idp.Client(),
		Clock:    clk,
		DB:       db.DB,
		IDs:      testkit.SeqIDGen(),
	})

	baseClaims := func() testkit.Claims {
		return testkit.Claims{
			Iss:   idp.URL,
			Sub:   "u1",
			Aud:   []string{audience},
			Scope: "mcp",
			Exp:   testkit.T0.Add(time.Hour),
			Iat:   testkit.T0,
		}
	}

	cases := []struct {
		name      string
		mint      func() string
		wantErr   error
		wantSubj  string
	}{
		{
			name:     "valid",
			mint:     func() string { return idp.Mint(baseClaims()) },
			wantSubj: "ext:" + idp.URL + "|u1",
		},
		{
			name: "wrong_iss",
			mint: func() string {
				c := baseClaims()
				c.Iss = "https://wrong-idp.example"
				return idp.Mint(c)
			},
			wantErr: authserver.ErrInvalidToken,
		},
		{
			name: "wrong_aud",
			mint: func() string {
				c := baseClaims()
				c.Aud = []string{"https://other.example/mcp"}
				return idp.Mint(c)
			},
			wantErr: authserver.ErrInvalidToken,
		},
		{
			name: "expired",
			mint: func() string {
				c := baseClaims()
				c.Exp = testkit.T0.Add(-time.Second)
				return idp.Mint(c)
			},
			wantErr: authserver.ErrInvalidToken,
		},
		{
			name: "nbf_future_beyond_leeway",
			mint: func() string {
				c := baseClaims()
				c.Nbf = testkit.T0.Add(61 * time.Second)
				return idp.Mint(c)
			},
			wantErr: authserver.ErrInvalidToken,
		},
		{
			name: "nbf_within_leeway_ok",
			mint: func() string {
				c := baseClaims()
				c.Nbf = testkit.T0.Add(30 * time.Second)
				return idp.Mint(c)
			},
			wantSubj: "ext:" + idp.URL + "|u1",
		},
		{
			name:    "alg_none",
			mint:    func() string { return idp.MintAlgNone(baseClaims()) },
			wantErr: authserver.ErrInvalidToken,
		},
		{
			name:    "alg_hs256_confusion",
			mint:    func() string { return idp.MintHS256(baseClaims(), idp.PublicKeyPEM()) },
			wantErr: authserver.ErrInvalidToken,
		},
		{
			name:    "unknown_kid",
			mint:    func() string { return idp.MintWithKid(baseClaims(), "does-not-exist") },
			wantErr: authserver.ErrInvalidToken,
		},
		{
			name: "scope_profile_only",
			mint: func() string {
				c := baseClaims()
				c.Scope = "profile"
				return idp.Mint(c)
			},
			wantErr: authserver.ErrInsufficientScope,
		},
		{
			name: "scp_claim_array_ok",
			mint: func() string {
				c := baseClaims()
				c.Scope = ""
				c.Scp = []string{"profile", "mcp"}
				return idp.Mint(c)
			},
			wantSubj: "ext:" + idp.URL + "|u1",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, scopes, err := verifier.Verify(ctx, tc.mint())
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("Verify() err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Verify() unexpected err: %v", err)
			}
			if p.Subject != tc.wantSubj {
				t.Errorf("Subject = %q, want %q", p.Subject, tc.wantSubj)
			}
			if !scopes.Has("mcp") {
				t.Errorf("scopes = %v, want mcp", scopes)
			}
		})
	}

	// Verify principal was persisted once in principals table with subject ext:<iss>|u1.
	var count int
	if err := db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM principals WHERE subject = ?`, "ext:"+idp.URL+"|u1").Scan(&count); err != nil {
		t.Fatalf("query principals: %v", err)
	}
	if count != 1 {
		t.Errorf("principals count = %d, want 1", count)
	}
}

// T-11-08-2
// FR-083 AC1
func TestJWTVerifier_RefetchOnUnknownKid(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	idp := testkit.NewFakeIdP(t)

	const audience = "https://srv.example/mcp"
	verifier := authserver.NewJWTVerifier(authserver.JWTConfig{
		Issuer:   idp.URL,
		JWKSURL:  idp.URL + "/jwks.json",
		Audience: audience,
		HTTP:     idp.Client(),
		Clock:    clk,
	})

	claims := testkit.Claims{
		Iss:   idp.URL,
		Sub:   "u1",
		Aud:   []string{audience},
		Scope: "mcp",
		Exp:   testkit.T0.Add(time.Hour),
	}

	// 1. Initial verify with k1 -> 1 JWKS fetch.
	if _, _, err := verifier.Verify(ctx, idp.Mint(claims)); err != nil {
		t.Fatalf("Verify k1: %v", err)
	}
	if got := idp.JWKSRequests(); got != 1 {
		t.Fatalf("JWKSRequests after k1 = %d, want 1", got)
	}

	// 2. Rotate key to k2 -> verifier refetches JWKS once (count=2) and accepts k2.
	idp.RotateKey()
	if _, _, err := verifier.Verify(ctx, idp.Mint(claims)); err != nil {
		t.Fatalf("Verify k2 after rotation: %v", err)
	}
	if got := idp.JWKSRequests(); got != 2 {
		t.Fatalf("JWKSRequests after rotation = %d, want 2", got)
	}

	// 3. Second unknown kid within 60 s -> throttled, JWKSRequests stays 2.
	clk.Advance(30 * time.Second)
	if _, _, err := verifier.Verify(ctx, idp.MintWithKid(claims, "unknown-kid-2")); !errors.Is(err, authserver.ErrInvalidToken) {
		t.Fatalf("Verify unknown kid = %v, want ErrInvalidToken", err)
	}
	if got := idp.JWKSRequests(); got != 2 {
		t.Fatalf("JWKSRequests after throttled miss = %d, want 2", got)
	}
}

func TestJWTVerifier_ES256Support(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)

	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate P-256 key: %v", err)
	}
	xBuf := make([]byte, 32)
	yBuf := make([]byte, 32)
	priv.X.FillBytes(xBuf)
	priv.Y.FillBytes(yBuf)

	jwksSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]string{{
				"kty": "EC",
				"crv": "P-256",
				"use": "sig",
				"alg": "ES256",
				"kid": "ec1",
				"x":   base64.RawURLEncoding.EncodeToString(xBuf),
				"y":   base64.RawURLEncoding.EncodeToString(yBuf),
			}},
		})
	}))
	t.Cleanup(jwksSrv.Close)

	hdrJSON, _ := json.Marshal(map[string]string{"alg": "ES256", "typ": "JWT", "kid": "ec1"})
	payJSON, _ := json.Marshal(map[string]any{
		"iss":   "https://ec-idp.example",
		"sub":   "ec-user",
		"aud":   "https://srv.example/mcp",
		"scope": "mcp",
		"exp":   testkit.T0.Add(time.Hour).Unix(),
	})
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(payJSON)
	digest := sha256.Sum256([]byte(signingInput))
	r, s, err := ecdsa.Sign(rand.Reader, priv, digest[:])
	if err != nil {
		t.Fatalf("ecdsa.Sign: %v", err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	jwtStr := signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)

	verifier := authserver.NewJWTVerifier(authserver.JWTConfig{
		Issuer:   "https://ec-idp.example",
		JWKSURL:  jwksSrv.URL,
		Audience: "https://srv.example/mcp",
		HTTP:     jwksSrv.Client(),
		Clock:    clk,
	})
	p, scopes, err := verifier.Verify(ctx, jwtStr)
	if err != nil {
		t.Fatalf("ES256 Verify failed: %v", err)
	}
	if p.Subject != "ext:https://ec-idp.example|ec-user" || !scopes.Has("mcp") {
		t.Errorf("unexpected ES256 result: p=%+v scopes=%v", p, scopes)
	}
}
