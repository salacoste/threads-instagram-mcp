package transport_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/internal/transport"
)

// T-11-09-4
// FR-085 AC1, AC2
func TestDaemonGuard_Matrix(t *testing.T) {
	const (
		port  = 8765
		token = "secret-daemon-bearer-value-43-characters-ok"
	)

	reached := false
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	})

	h := transport.DaemonGuard(transport.DaemonGuardConfig{
		Port:   port,
		Bearer: func() []byte { return []byte(token) },
	}, okHandler)

	cases := []struct {
		name         string
		host         string
		origin       string
		secFetchSite string
		auth         string
		wantStatus   int
		wantReason   string
	}{
		{
			name:       "loopback_no_origin_valid_bearer",
			host:       "127.0.0.1:8765",
			auth:       "Bearer " + token,
			wantStatus: http.StatusOK,
		},
		{
			name:         "localhost_trusted_origin_valid_bearer",
			host:         "localhost:8765",
			origin:       "http://localhost:8765",
			secFetchSite: "same-origin",
			auth:         "Bearer " + token,
			wantStatus:   http.StatusOK,
		},
		{
			name:       "loopback_trusted_origin_127_valid_bearer",
			host:       "127.0.0.1:8765",
			origin:     "http://127.0.0.1:8765",
			auth:       "Bearer " + token,
			wantStatus: http.StatusOK,
		},
		{
			name:       "missing_bearer",
			host:       "127.0.0.1:8765",
			wantStatus: http.StatusUnauthorized,
			wantReason: "bearer",
		},
		{
			name:       "wrong_bearer",
			host:       "127.0.0.1:8765",
			auth:       "Bearer wrong-token",
			wantStatus: http.StatusUnauthorized,
			wantReason: "bearer",
		},
		{
			name:         "foreign_origin_rejected",
			host:         "127.0.0.1:8765",
			origin:       "https://evil.example",
			secFetchSite: "cross-site",
			auth:         "Bearer " + token,
			wantStatus:   http.StatusForbidden,
			wantReason:   "origin",
		},
		{
			name:       "null_origin_rejected",
			host:       "127.0.0.1:8765",
			origin:     "null",
			auth:       "Bearer " + token,
			wantStatus: http.StatusForbidden,
			wantReason: "origin",
		},
		{
			name:         "cross_site_sec_fetch_without_origin_rejected",
			host:         "127.0.0.1:8765",
			secFetchSite: "cross-site",
			auth:         "Bearer " + token,
			wantStatus:   http.StatusForbidden,
			wantReason:   "origin",
		},
		{
			name:       "dns_rebinding_host_rejected",
			host:       "evil.example:8765",
			auth:       "Bearer " + token,
			wantStatus: http.StatusForbidden,
			wantReason: "host",
		},
		{
			name:       "wrong_port_host_rejected",
			host:       "127.0.0.1:9999",
			auth:       "Bearer " + token,
			wantStatus: http.StatusForbidden,
			wantReason: "host",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reached = false
			req := httptest.NewRequest(http.MethodPost, "http://"+tc.host+"/mcp", strings.NewReader(`{}`))
			req.Host = tc.host
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.secFetchSite != "" {
				req.Header.Set("Sec-Fetch-Site", tc.secFetchSite)
			}
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}

			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body: %s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantStatus == http.StatusOK {
				if !reached {
					t.Fatal("next handler was not called on valid request")
				}
				return
			}
			if reached {
				t.Fatal("next handler must not be called on rejected request")
			}
			var body map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode error JSON: %v", err)
			}
			if body["reason"] != tc.wantReason {
				t.Errorf("reason = %q, want %q", body["reason"], tc.wantReason)
			}
		})
	}
}

// T-11-09-1
// FR-085 AC1
func TestValidateDaemonBind(t *testing.T) {
	okAddrs := []string{"", "127.0.0.1", "127.0.0.1:8765", "localhost:8765", "::1", "[::1]:8765"}
	for _, addr := range okAddrs {
		if err := transport.ValidateDaemonBind(addr); err != nil {
			t.Errorf("ValidateDaemonBind(%q) = %v, want nil", addr, err)
		}
	}
	badAddrs := []string{"0.0.0.0", "0.0.0.0:8765", "192.168.1.10:8765", "example.com:8765"}
	for _, addr := range badAddrs {
		err := transport.ValidateDaemonBind(addr)
		if err == nil {
			t.Errorf("ValidateDaemonBind(%q) = nil, want error", addr)
			continue
		}
		if !strings.Contains(err.Error(), "daemon mode binds loopback only") {
			t.Errorf("ValidateDaemonBind(%q) error = %q, want substring 'daemon mode binds loopback only'", addr, err.Error())
		}
	}
}

// T-11-09-2
// FR-085 AC1
func TestLoadOrCreateAndRotateDaemonToken(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)

	key := make([]byte, secrets.KEKSize)
	for i := range key {
		key[i] = byte(i + 1)
	}
	env := secrets.NewEnvelope(secrets.StaticKEK("", key))
	vault := secrets.NewVault(db.DB, env, clk)
	reg := obs.NewSecretRegistry()

	tok1, err := transport.LoadOrCreateDaemonToken(ctx, vault, reg)
	if err != nil {
		t.Fatalf("LoadOrCreateDaemonToken first: %v", err)
	}
	if len(tok1) != 43 {
		t.Fatalf("token length = %d, want 43 base64url chars", len(tok1))
	}
	if got := reg.RedactString("Bearer " + tok1); strings.Contains(got, tok1) {
		t.Fatalf("token was not registered in SecretRegistry: %q", got)
	}

	// Second call loads the exact same token from vault.
	tok2, err := transport.LoadOrCreateDaemonToken(ctx, vault, reg)
	if err != nil {
		t.Fatalf("LoadOrCreateDaemonToken second: %v", err)
	}
	if tok2 != tok1 {
		t.Fatalf("second load returned %q, want %q", tok2, tok1)
	}

	// Rotate creates a new token and registers it too.
	tok3, err := transport.RotateDaemonToken(ctx, vault, reg)
	if err != nil {
		t.Fatalf("RotateDaemonToken: %v", err)
	}
	if len(tok3) != 43 || tok3 == tok1 {
		t.Fatalf("rotated token = %q (len %d), want distinct 43-char token", tok3, len(tok3))
	}
	if got := reg.RedactString("Bearer " + tok3); strings.Contains(got, tok3) {
		t.Fatalf("rotated token was not registered in SecretRegistry: %q", got)
	}

	// Subsequent LoadOrCreate returns the rotated token.
	tok4, err := transport.LoadOrCreateDaemonToken(ctx, vault, reg)
	if err != nil {
		t.Fatalf("LoadOrCreateDaemonToken after rotate: %v", err)
	}
	if tok4 != tok3 {
		t.Fatalf("post-rotate load = %q, want %q", tok4, tok3)
	}
}
