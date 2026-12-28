package authserver

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
	"github.com/salacoste/threads-instagram-mcp/internal/netguard"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	defaultJWKSCacheTTL      = 10 * time.Minute
	defaultJWKSRefetchWindow = time.Minute
	defaultJWTLeeway         = 60 * time.Second
	maxJWKSBytes             = 256 * 1024
)

// JWTConfig configures NewJWTVerifier for External IdP mode (STORY-11-08 / FR-083 AC1).
type JWTConfig struct {
	Issuer             string
	JWKSURL            string
	Audience           string
	HTTP               *http.Client // guarded client (netguard in prod, server.Client() in tests)
	Clock              clock.Clock
	DB                 *store.DB     // optional; when set, upserts principal subject="ext:<iss>|<sub>"
	IDs                idgen.IDGen   // optional; defaults to ULID
	CacheTTL           time.Duration // default 10m
	RefetchMinInterval time.Duration // default 1m
	Leeway             time.Duration // default 60s (applied to nbf)
}

type jwkKey struct {
	kid string
	alg string
	pub crypto.PublicKey
}

type jwtVerifier struct {
	issuer        string
	jwksURL       string
	audience      string
	hc            *http.Client
	clk           clock.Clock
	db            *store.DB
	ids           idgen.IDGen
	cacheTTL      time.Duration
	refetchWindow time.Duration
	leeway        time.Duration

	mu             sync.RWMutex
	keys           map[string]jwkKey
	cacheExpiresAt time.Time
	lastMissFetch  time.Time
}

// NewJWTVerifier constructs a pure-stdlib RS256/ES256 JWKS TokenVerifier (STORY-11-08).
// Explicitly pins allowed algorithms to {RS256, ES256}, rejecting "none" and all HS* algorithms.
func NewJWTVerifier(cfg JWTConfig) TokenVerifier {
	clk := cfg.Clock
	if clk == nil {
		clk = clock.Real{}
	}
	ids := cfg.IDs
	if ids == nil {
		ids = idgen.NewULID(clk, nil)
	}
	hc := cfg.HTTP
	if hc == nil {
		hc = netguard.New(netguard.Policy{
			AllowHTTP:       false,
			MaxRedirects:    0,
			MaxRedirectsSet: true,
			MaxBytes:        maxJWKSBytes,
			Timeout:         5 * time.Second,
		})
	}
	cacheTTL := cfg.CacheTTL
	if cacheTTL <= 0 {
		cacheTTL = defaultJWKSCacheTTL
	}
	refetchWindow := cfg.RefetchMinInterval
	if refetchWindow <= 0 {
		refetchWindow = defaultJWKSRefetchWindow
	}
	leeway := cfg.Leeway
	if leeway <= 0 {
		leeway = defaultJWTLeeway
	}
	return &jwtVerifier{
		issuer:        strings.TrimSpace(cfg.Issuer),
		jwksURL:       strings.TrimSpace(cfg.JWKSURL),
		audience:      strings.TrimSpace(cfg.Audience),
		hc:            hc,
		clk:           clk,
		db:            cfg.DB,
		ids:           ids,
		cacheTTL:      cacheTTL,
		refetchWindow: refetchWindow,
		leeway:        leeway,
		keys:          make(map[string]jwkKey),
	}
}

func (v *jwtVerifier) Verify(ctx context.Context, rawToken string) (Principal, Scopes, error) {
	parts := strings.Split(rawToken, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return Principal{}, nil, ErrInvalidToken
	}

	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return Principal{}, nil, ErrInvalidToken
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return Principal{}, nil, ErrInvalidToken
	}

	// Strictly pin accepted signing algorithms: RS256 and ES256 only (STORY-11-08 AC2).
	if hdr.Alg != "RS256" && hdr.Alg != "ES256" {
		return Principal{}, nil, ErrInvalidToken
	}
	if hdr.Kid == "" {
		return Principal{}, nil, ErrInvalidToken
	}

	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return Principal{}, nil, ErrInvalidToken
	}

	key, ok := v.resolveKey(ctx, hdr.Kid)
	if !ok {
		return Principal{}, nil, ErrInvalidToken
	}

	signingInput := parts[0] + "." + parts[1]
	if !verifyJWSSignature(hdr.Alg, key.pub, []byte(signingInput), sigBytes) {
		return Principal{}, nil, ErrInvalidToken
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return Principal{}, nil, ErrInvalidToken
	}
	var claims map[string]any
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return Principal{}, nil, ErrInvalidToken
	}

	iss, _ := claims["iss"].(string)
	if v.issuer == "" || iss != v.issuer {
		return Principal{}, nil, ErrInvalidToken
	}
	if !audienceContains(claims["aud"], v.audience) {
		return Principal{}, nil, ErrInvalidToken
	}
	sub, _ := claims["sub"].(string)
	if strings.TrimSpace(sub) == "" {
		return Principal{}, nil, ErrInvalidToken
	}

	now := v.clk.Now().UTC()
	expUnix, ok := numericClaim(claims["exp"])
	if !ok {
		return Principal{}, nil, ErrInvalidToken
	}
	if !now.Before(time.Unix(expUnix, 0).UTC()) {
		return Principal{}, nil, ErrInvalidToken
	}
	if nbfRaw, exists := claims["nbf"]; exists {
		nbfUnix, ok := numericClaim(nbfRaw)
		if !ok {
			return Principal{}, nil, ErrInvalidToken
		}
		if time.Unix(nbfUnix, 0).UTC().After(now.Add(v.leeway)) {
			return Principal{}, nil, ErrInvalidToken
		}
	}

	scopes := extractJWTScopes(claims)
	if !scopes.Has(ScopeMCP) {
		return Principal{}, scopes, ErrInsufficientScope
	}

	subject := "ext:" + iss + "|" + sub
	principalID := subject
	if v.db != nil {
		var err error
		principalID, err = v.ensurePrincipal(ctx, subject, now)
		if err != nil {
			return Principal{}, nil, fmt.Errorf("authserver: upsert external principal: %w", err)
		}
	}
	return Principal{ID: principalID, Subject: subject}, scopes, nil
}

func (v *jwtVerifier) resolveKey(ctx context.Context, kid string) (jwkKey, bool) {
	now := v.clk.Now().UTC()

	v.mu.RLock()
	hasCache := !v.cacheExpiresAt.IsZero() && now.Before(v.cacheExpiresAt)
	key, found := v.keys[kid]
	v.mu.RUnlock()

	if hasCache && found {
		return key, true
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	// Re-check under write lock.
	now = v.clk.Now().UTC()
	hasCache = !v.cacheExpiresAt.IsZero() && now.Before(v.cacheExpiresAt)
	if hasCache {
		if k, ok := v.keys[kid]; ok {
			return k, true
		}
		// Cache is still fresh, kid is unknown: throttle miss refetches to at most once per RefetchMinInterval.
		if !v.lastMissFetch.IsZero() && now.Sub(v.lastMissFetch) < v.refetchWindow {
			return jwkKey{}, false
		}
		v.lastMissFetch = now
	}

	fetched, err := v.fetchJWKS(ctx)
	if err != nil {
		return jwkKey{}, false
	}
	v.keys = fetched
	v.cacheExpiresAt = now.Add(v.cacheTTL)

	k, ok := v.keys[kid]
	return k, ok
}

func (v *jwtVerifier) fetchJWKS(ctx context.Context) (map[string]jwkKey, error) {
	if v.jwksURL == "" || v.hc == nil {
		return nil, errors.New("jwks url not configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.jwksURL, nil) // #nosec G704 -- operator-configured JWKS URL fetched via SSRF-guarded netguard client
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := v.hc.Do(req) // #nosec G704 -- operator-configured JWKS URL fetched via SSRF-guarded netguard client
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("jwks HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxJWKSBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxJWKSBytes {
		return nil, errors.New("jwks response too large")
	}

	var doc struct {
		Keys []rawJWK `json:"keys"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, err
	}

	out := make(map[string]jwkKey, len(doc.Keys))
	for _, raw := range doc.Keys {
		if raw.Kid == "" {
			continue
		}
		if raw.Use != "" && raw.Use != "sig" {
			continue
		}
		pub, err := parseJWKPublicKey(raw)
		if err != nil {
			continue
		}
		out[raw.Kid] = jwkKey{
			kid: raw.Kid,
			alg: raw.Alg,
			pub: pub,
		}
	}
	return out, nil
}

type rawJWK struct {
	Kty string `json:"kty"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

func parseJWKPublicKey(j rawJWK) (crypto.PublicKey, error) {
	switch j.Kty {
	case "RSA":
		nBytes, err := base64.RawURLEncoding.DecodeString(j.N)
		if err != nil || len(nBytes) == 0 {
			return nil, errors.New("invalid RSA n")
		}
		eBytes, err := base64.RawURLEncoding.DecodeString(j.E)
		if err != nil || len(eBytes) == 0 || len(eBytes) > 8 {
			return nil, errors.New("invalid RSA e")
		}
		eVal := new(big.Int).SetBytes(eBytes).Int64()
		if eVal <= 1 || eVal > math.MaxInt32 {
			return nil, errors.New("invalid RSA exponent")
		}
		return &rsa.PublicKey{
			N: new(big.Int).SetBytes(nBytes),
			E: int(eVal),
		}, nil
	case "EC":
		if j.Crv != "P-256" {
			return nil, errors.New("unsupported EC curve")
		}
		xBytes, err := base64.RawURLEncoding.DecodeString(j.X)
		if err != nil || len(xBytes) == 0 {
			return nil, errors.New("invalid EC x")
		}
		yBytes, err := base64.RawURLEncoding.DecodeString(j.Y)
		if err != nil || len(yBytes) == 0 {
			return nil, errors.New("invalid EC y")
		}
		if len(xBytes) > 32 || len(yBytes) > 32 {
			return nil, errors.New("invalid EC coordinate length")
		}
		var uncompressed [65]byte
		uncompressed[0] = 0x04
		copy(uncompressed[1+32-len(xBytes):33], xBytes)
		copy(uncompressed[33+32-len(yBytes):65], yBytes)
		pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), uncompressed[:])
		if err != nil {
			return nil, errors.New("EC point not on P-256 curve")
		}
		return pub, nil
	default:
		return nil, errors.New("unsupported JWK kty")
	}
}

func verifyJWSSignature(alg string, pub crypto.PublicKey, signingInput, sig []byte) bool {
	digest := sha256.Sum256(signingInput)
	switch alg {
	case "RS256":
		rsaPub, ok := pub.(*rsa.PublicKey)
		if !ok || rsaPub == nil {
			return false
		}
		return rsa.VerifyPKCS1v15(rsaPub, crypto.SHA256, digest[:], sig) == nil
	case "ES256":
		ecPub, ok := pub.(*ecdsa.PublicKey)
		if !ok || ecPub == nil || ecPub.Curve != elliptic.P256() {
			return false
		}
		// JWS ES256 signature is fixed 64 bytes: 32-byte big-endian R || 32-byte big-endian S.
		if len(sig) != 64 {
			return false
		}
		r := new(big.Int).SetBytes(sig[:32])
		s := new(big.Int).SetBytes(sig[32:])
		return ecdsa.Verify(ecPub, digest[:], r, s)
	default:
		return false
	}
}

func audienceContains(rawAud any, want string) bool {
	if want == "" || rawAud == nil {
		return false
	}
	switch v := rawAud.(type) {
	case string:
		return v == want
	case []any:
		for _, elem := range v {
			if s, ok := elem.(string); ok && s == want {
				return true
			}
		}
	}
	return false
}

func numericClaim(v any) (int64, bool) {
	switch x := v.(type) {
	case float64:
		return int64(x), true
	case int64:
		return x, true
	case json.Number:
		n, err := x.Int64()
		return n, err == nil
	default:
		return 0, false
	}
}

func extractJWTScopes(claims map[string]any) Scopes {
	var out []string
	if sc, ok := claims["scope"].(string); ok {
		out = append(out, strings.Fields(sc)...)
	}
	switch scp := claims["scp"].(type) {
	case string:
		out = append(out, strings.Fields(scp)...)
	case []any:
		for _, elem := range scp {
			if s, ok := elem.(string); ok {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					out = append(out, trimmed)
				}
			}
		}
	}
	return Scopes(out)
}

func (v *jwtVerifier) ensurePrincipal(ctx context.Context, subject string, now time.Time) (string, error) {
	var id string
	err := v.db.SQL().QueryRowContext(ctx, `
		SELECT id FROM principals WHERE kind = ? AND subject = ?
	`, accounts.PrincipalKindOAuthSubject, subject).Scan(&id)
	if err == nil && id != "" {
		return id, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}

	tx, err := v.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	err = tx.QueryRowContext(ctx, `
		SELECT id FROM principals WHERE kind = ? AND subject = ?
	`, accounts.PrincipalKindOAuthSubject, subject).Scan(&id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		id = v.ids.New("pr")
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO principals (id, kind, subject, created_at)
			VALUES (?, ?, ?, ?)
		`, id, accounts.PrincipalKindOAuthSubject, subject, formatTime(now)); err != nil {
			return "", err
		}
	case err != nil:
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	committed = true
	return id, nil
}
