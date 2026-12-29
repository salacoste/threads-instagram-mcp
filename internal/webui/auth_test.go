package webui_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/webui"
)

func TestWebUI_DaemonBootstrapCodeSingleUseAndExpiry(t *testing.T) {
	h := newStudioHarness(t, harnessOpts{mode: "daemon"})

	// 1. Mint a 60s bootstrap code using daemon bearer.
	rec := h.doJSON(http.MethodPost, "http://127.0.0.1:8765/studio/auth/bootstrap", nil, nil, "", h.daemonTok)
	if rec.Code != http.StatusOK {
		t.Fatalf("bootstrap status = %d body=%s", rec.Code, rec.Body.String())
	}
	var boot struct {
		Code      string `json:"code"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &boot); err != nil || boot.Code == "" {
		t.Fatalf("bootstrap decode failed: %v %+v", err, boot)
	}

	// Raw bootstrap code must be registered in SecretRegistry so it redacts automatically.
	if got := string(obs.RedactJSONWith([]byte(`{"msg":"`+boot.Code+`"}`), h.reg)); strings.Contains(got, boot.Code) {
		t.Fatalf("bootstrap code was not registered in SecretRegistry: %s", got)
	}

	// 2. Exchange code for HttpOnly SameSite=Strict cookie.
	exch := h.doJSON(http.MethodPost, "http://127.0.0.1:8765/studio/auth/exchange", map[string]string{"code": boot.Code}, nil, "", "")
	if exch.Code != http.StatusOK {
		t.Fatalf("exchange status = %d body=%s", exch.Code, exch.Body.String())
	}
	cookies := exch.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != webui.StudioSessionCookieName {
		t.Fatalf("unexpected cookies: %+v", cookies)
	}
	if !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie flags: HttpOnly=%v SameSite=%v", cookies[0].HttpOnly, cookies[0].SameSite)
	}
	if got := string(obs.RedactJSONWith([]byte(`{"msg":"`+cookies[0].Value+`"}`), h.reg)); strings.Contains(got, cookies[0].Value) {
		t.Fatalf("session cookie value was not registered in SecretRegistry: %s", got)
	}

	// 3. Replaying the same bootstrap code MUST fail with 401.
	replay := h.doJSON(http.MethodPost, "http://127.0.0.1:8765/studio/auth/exchange", map[string]string{"code": boot.Code}, nil, "", "")
	if replay.Code != http.StatusUnauthorized {
		t.Fatalf("replayed bootstrap code status = %d, want 401", replay.Code)
	}

	// 4. Expired bootstrap code (>60s) MUST fail with 401.
	rec2 := h.doJSON(http.MethodPost, "http://127.0.0.1:8765/studio/auth/bootstrap", nil, nil, "", h.daemonTok)
	var boot2 struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(rec2.Body.Bytes(), &boot2)
	h.clk.Advance(webui.DefaultBootstrapCodeTTL + time.Second)
	expired := h.doJSON(http.MethodPost, "http://127.0.0.1:8765/studio/auth/exchange", map[string]string{"code": boot2.Code}, nil, "", "")
	if expired.Code != http.StatusUnauthorized {
		t.Fatalf("expired bootstrap code status = %d, want 401", expired.Code)
	}
}

func TestWebUI_DaemonHostAndOriginGuards(t *testing.T) {
	h := newStudioHarness(t, harnessOpts{mode: "daemon"})
	cookie, csrf := h.daemonLogin()

	// Non-loopback Host header (DNS rebinding) -> 403.
	reqHost := httptest.NewRequest(http.MethodGet, "http://evil.example/api/v1/session", nil)
	reqHost.Host = "evil.example:8765"
	reqHost.AddCookie(cookie)
	recHost := httptest.NewRecorder()
	h.mux.ServeHTTP(recHost, reqHost)
	if recHost.Code != http.StatusForbidden {
		t.Fatalf("non-loopback Host status = %d, want 403", recHost.Code)
	}

	// Untrusted Origin header -> 403.
	reqOrig := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8765/api/v1/drafts", strings.NewReader(`{"platform":"threads","payload":{"text":"hi"}}`))
	reqOrig.Host = "127.0.0.1:8765"
	reqOrig.Header.Set("Origin", "https://evil.example")
	reqOrig.Header.Set("X-CSRF-Token", csrf)
	reqOrig.AddCookie(cookie)
	recOrig := httptest.NewRecorder()
	h.mux.ServeHTTP(recOrig, reqOrig)
	if recOrig.Code != http.StatusForbidden {
		t.Fatalf("evil Origin status = %d, want 403", recOrig.Code)
	}

	// Sec-Fetch-Site: cross-site -> 403 (http.CrossOriginProtection).
	reqSFS := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8765/api/v1/drafts", strings.NewReader(`{"platform":"threads","payload":{"text":"hi"}}`))
	reqSFS.Host = "127.0.0.1:8765"
	reqSFS.Header.Set("Sec-Fetch-Site", "cross-site")
	reqSFS.Header.Set("X-CSRF-Token", csrf)
	reqSFS.AddCookie(cookie)
	recSFS := httptest.NewRecorder()
	h.mux.ServeHTTP(recSFS, reqSFS)
	if recSFS.Code != http.StatusForbidden {
		t.Fatalf("Sec-Fetch-Site cross-site status = %d, want 403", recSFS.Code)
	}
}

func TestWebUI_CSRFDoubleDefense(t *testing.T) {
	h := newStudioHarness(t, harnessOpts{mode: "daemon"})
	cookie, csrf := h.daemonLogin()

	body := map[string]any{
		"platform": "threads",
		"payload":  map[string]any{"text": "hello csrf"},
	}

	// Missing X-CSRF-Token -> 403.
	recMissing := h.doJSON(http.MethodPost, "http://127.0.0.1:8765/api/v1/drafts", body, cookie, "", "")
	if recMissing.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF status = %d, want 403", recMissing.Code)
	}

	// Wrong X-CSRF-Token -> 403.
	recBad := h.doJSON(http.MethodPost, "http://127.0.0.1:8765/api/v1/drafts", body, cookie, "deadbeef", "")
	if recBad.Code != http.StatusForbidden {
		t.Fatalf("bad CSRF status = %d, want 403", recBad.Code)
	}

	// Valid X-CSRF-Token -> 201 Created.
	recOK := h.doJSON(http.MethodPost, "http://127.0.0.1:8765/api/v1/drafts", body, cookie, csrf, "")
	if recOK.Code != http.StatusCreated {
		t.Fatalf("valid CSRF status = %d body=%s, want 201", recOK.Code, recOK.Body.String())
	}
}

func TestWebUI_RemoteModeOpenRedirectAndCrossPrincipalIsolation(t *testing.T) {
	// Open-redirect sanitizer tests.
	for _, bad := range []string{"//evil.com", "https://evil.com/studio", "/\\evil.com", "/other", "/studio\r\nX: y"} {
		if got := webui.SanitizeReturnTo(bad); got != "/studio" {
			t.Errorf("SanitizeReturnTo(%q) = %q, want /studio", bad, got)
		}
	}
	if got := webui.SanitizeReturnTo("/studio/approvals?tab=1"); got != "/studio/approvals?tab=1" {
		t.Errorf("SanitizeReturnTo valid = %q", got)
	}

	h := newStudioHarness(t, harnessOpts{mode: "remote"})

	// Unauthenticated HTML nav -> 302 to /login?return_to=/studio...
	recNav := httptest.NewRecorder()
	h.mux.ServeHTTP(recNav, httptest.NewRequest(http.MethodGet, "https://studio.example.test/studio/calendar", nil))
	if recNav.Code != http.StatusFound {
		t.Fatalf("unauth remote /studio status = %d, want 302", recNav.Code)
	}
	if loc := recNav.Header().Get("Location"); !strings.Contains(loc, "return_to=%2Fstudio%2Fcalendar") {
		t.Fatalf("unexpected redirect location = %q", loc)
	}

	// Principal A prepares an op; Principal B gets 404.
	opA, err := h.opsSvc.Prepare(context.Background(), ops.PrepareInput{
		Principal: "prn_alice",
		AccountID: "acc_alice",
		Intent:    domain.PostIntent{Text: "Alice private op"},
		Preview:   "Alice private op",
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	cookieB, _ := h.remoteLogin("prn_bob", "bob")
	recForeign := h.doJSON(http.MethodGet, "https://studio.example.test/api/v1/approvals/"+opA.ID, nil, cookieB, "", "")
	if recForeign.Code != http.StatusNotFound {
		t.Fatalf("cross-principal GET approval status = %d, want 404", recForeign.Code)
	}
}
