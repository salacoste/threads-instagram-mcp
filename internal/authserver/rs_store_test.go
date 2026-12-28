package authserver_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/authserver"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func sha256HexTest(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func testKEK() secrets.KEKProvider {
	k := make([]byte, secrets.KEKSize)
	for i := range k {
		k[i] = byte(0x50 + i)
	}
	return secrets.StaticKEK("", k)
}

// T-11-02-6
// FR-010 AC4
func TestValidateRemoteStartup(t *testing.T) {
	ctx := context.Background()
	goodKEK := testKEK()
	emptyKEK := secrets.KEKChain() // no providers -> CodeKEKUnavailable

	cases := []struct {
		name    string
		cfg     authserver.RemoteStartupConfig
		kek     secrets.KEKProvider
		wantErr string
	}{
		{
			name: "remote_https_ok",
			cfg: authserver.RemoteStartupConfig{
				Mode:      "remote",
				PublicURL: "https://mcp.example.com",
			},
			kek: goodKEK,
		},
		{
			name: "remote_no_url",
			cfg: authserver.RemoteStartupConfig{
				Mode: "remote",
			},
			kek:     goodKEK,
			wantErr: "public-url is required in remote mode",
		},
		{
			name: "remote_http_rejected_without_flag",
			cfg: authserver.RemoteStartupConfig{
				Mode:      "remote",
				PublicURL: "http://127.0.0.1:8080",
			},
			kek:     goodKEK,
			wantErr: "public-url must use https in remote mode",
		},
		{
			name: "remote_http_allowed_with_test_flag",
			cfg: authserver.RemoteStartupConfig{
				Mode:                   "remote",
				PublicURL:              "http://127.0.0.1:8080",
				AllowInsecurePublicURL: true,
			},
			kek: goodKEK,
		},
		{
			name: "remote_nil_kek",
			cfg: authserver.RemoteStartupConfig{
				Mode:      "remote",
				PublicURL: "https://mcp.example.com",
			},
			kek:     nil,
			wantErr: "KEK is required in remote mode",
		},
		{
			name: "remote_unavailable_kek",
			cfg: authserver.RemoteStartupConfig{
				Mode:      "remote",
				PublicURL: "https://mcp.example.com",
			},
			kek:     emptyKEK,
			wantErr: "KEK is required in remote mode",
		},
		{
			name: "local_no_url_ok",
			cfg: authserver.RemoteStartupConfig{
				Mode: "local",
			},
			kek: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := authserver.ValidateRemoteStartup(ctx, tc.cfg, tc.kek)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateRemoteStartup() = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("ValidateRemoteStartup() = nil, want error containing %q", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error = %q, want substring %q", err.Error(), tc.wantErr)
			}
		})
	}
}

// T-11-02-3
// FR-081 AC1
func TestPRMHandler_Document(t *testing.T) {
	h := authserver.PRMHandler("https://mcp.example.com/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/.well-known/oauth-protected-resource", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	var doc authserver.PRMDocument
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("unmarshal PRM: %v", err)
	}
	if doc.Resource != "https://mcp.example.com/mcp" {
		t.Errorf("resource = %q, want https://mcp.example.com/mcp", doc.Resource)
	}
	if len(doc.AuthorizationServers) != 1 || doc.AuthorizationServers[0] != "https://mcp.example.com" {
		t.Errorf("authorization_servers = %v, want [https://mcp.example.com]", doc.AuthorizationServers)
	}
	if len(doc.ScopesSupported) != 1 || doc.ScopesSupported[0] != "mcp" {
		t.Errorf("scopes_supported = %v, want [mcp]", doc.ScopesSupported)
	}
	if len(doc.BearerMethodsSupported) != 1 || doc.BearerMethodsSupported[0] != "header" {
		t.Errorf("bearer_methods_supported = %v, want [header]", doc.BearerMethodsSupported)
	}

	// Custom external auth server list.
	extH := authserver.PRMHandler("https://mcp.example.com", []string{"https://idp.example.org"})
	rec2 := httptest.NewRecorder()
	extH.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/.well-known/oauth-protected-resource", nil))
	var doc2 authserver.PRMDocument
	if err := json.Unmarshal(rec2.Body.Bytes(), &doc2); err != nil {
		t.Fatalf("unmarshal external PRM: %v", err)
	}
	if len(doc2.AuthorizationServers) != 1 || doc2.AuthorizationServers[0] != "https://idp.example.org" {
		t.Errorf("external authorization_servers = %v, want [https://idp.example.org]", doc2.AuthorizationServers)
	}
}

// T-11-02-4
// FR-081 AC1, AC2
func TestRS_RejectsInvalidTokens(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	reg := obs.NewSecretRegistry()

	const (
		publicURL = "https://srv.example"
		resource  = "https://srv.example/mcp"
		prmURL    = "https://srv.example/.well-known/oauth-protected-resource"
	)

	// Seed principal and opaque token rows directly in oauth_tokens.
	if _, err := db.SQL().ExecContext(ctx, `
		INSERT INTO principals (id, kind, subject, created_at)
		VALUES ('pr_0001', 'oauth_subject', 'threads:1001', ?)
	`, testkit.T0.Format(time.RFC3339Nano)); err != nil {
		t.Fatalf("seed principal: %v", err)
	}

	insertTok := func(raw, res, scope string, exp time.Time) {
		t.Helper()
		if _, err := db.SQL().ExecContext(ctx, `
			INSERT INTO oauth_tokens (token_hash, resource, scope, expires_at, principal_id, kind, client_id, family_id, family_expires_at, used_at, revoked_at)
			VALUES (?, ?, ?, ?, 'pr_0001', 'access', 'c1', 'fam_1', ?, '', '')
		`, sha256HexTest(raw), res, scope, exp.UTC().Format(time.RFC3339Nano), exp.UTC().Format(time.RFC3339Nano)); err != nil {
			t.Fatalf("insert token: %v", err)
		}
	}

	insertTok("tok_valid", resource, "mcp", testkit.T0.Add(time.Hour))
	insertTok("tok_expired", resource, "mcp", testkit.T0.Add(-time.Second))
	insertTok("tok_wrong_res", "https://other.example/mcp", "mcp", testkit.T0.Add(time.Hour))
	insertTok("tok_profile_only", resource, "profile", testkit.T0.Add(time.Hour))

	verifier := authserver.NewOpaqueVerifier(db.DB, clk, resource, reg)
	var gotPrincipal authserver.Principal
	protected := authserver.RSMiddleware(verifier, prmURL, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := authserver.PrincipalFrom(r.Context())
		if !ok {
			t.Error("PrincipalFrom(ctx) returned false inside protected handler")
		}
		gotPrincipal = p
		w.WriteHeader(http.StatusOK)
	}))

	// Verify all three MCP HTTP methods (GET, POST, DELETE) return 401 with resource_metadata when unauthenticated.
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
		rec := httptest.NewRecorder()
		protected.ServeHTTP(rec, httptest.NewRequest(method, "/mcp", nil))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s /mcp without token: status = %d, want 401", method, rec.Code)
		}
		wantHdr := `Bearer resource_metadata="` + prmURL + `"`
		if got := rec.Header().Get("WWW-Authenticate"); got != wantHdr {
			t.Errorf("%s WWW-Authenticate = %q, want %q", method, got, wantHdr)
		}
		if rec.Body.Len() != 0 {
			t.Errorf("%s unauthenticated body = %q, want empty", method, rec.Body.String())
		}
	}

	cases := []struct {
		name           string
		path           string
		authHeader     string
		wantStatus     int
		wantWWWContain []string
		wantPrincipal  string
	}{
		{
			name:           "unknown_token",
			path:           "/mcp",
			authHeader:     "Bearer unknown_raw_token",
			wantStatus:     http.StatusUnauthorized,
			wantWWWContain: []string{`error="invalid_token"`, `resource_metadata="` + prmURL + `"`},
		},
		{
			name:           "expired",
			path:           "/mcp",
			authHeader:     "Bearer tok_expired",
			wantStatus:     http.StatusUnauthorized,
			wantWWWContain: []string{`error="invalid_token"`, `resource_metadata="` + prmURL + `"`},
		},
		{
			name:           "wrong_resource",
			path:           "/mcp",
			authHeader:     "Bearer tok_wrong_res",
			wantStatus:     http.StatusUnauthorized,
			wantWWWContain: []string{`error="invalid_token"`, `resource_metadata="` + prmURL + `"`},
		},
		{
			name:           "scope_profile_only",
			path:           "/mcp",
			authHeader:     "Bearer tok_profile_only",
			wantStatus:     http.StatusForbidden,
			wantWWWContain: []string{`error="insufficient_scope"`, `scope="mcp"`},
		},
		{
			name:           "query_param_token_rejected",
			path:           "/mcp?access_token=tok_valid",
			authHeader:     "",
			wantStatus:     http.StatusUnauthorized,
			wantWWWContain: []string{`resource_metadata="` + prmURL + `"`},
		},
		{
			name:          "valid",
			path:          "/mcp",
			authHeader:    "Bearer tok_valid",
			wantStatus:    http.StatusOK,
			wantPrincipal: "pr_0001",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotPrincipal = authserver.Principal{}
			req := httptest.NewRequest(http.MethodPost, tc.path, nil)
			if tc.authHeader != "" {
				req.Header.Set("Authorization", tc.authHeader)
			}
			rec := httptest.NewRecorder()
			protected.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (WWW-Authenticate=%q)", rec.Code, tc.wantStatus, rec.Header().Get("WWW-Authenticate"))
			}
			www := rec.Header().Get("WWW-Authenticate")
			for _, sub := range tc.wantWWWContain {
				if !strings.Contains(www, sub) {
					t.Errorf("WWW-Authenticate = %q, want substring %q", www, sub)
				}
			}
			if tc.wantPrincipal != "" {
				if gotPrincipal.ID != tc.wantPrincipal {
					t.Errorf("principal ID = %q, want %q", gotPrincipal.ID, tc.wantPrincipal)
				}
				if gotPrincipal.Subject != "threads:1001" {
					t.Errorf("principal Subject = %q, want threads:1001", gotPrincipal.Subject)
				}
			}
		})
	}
}
