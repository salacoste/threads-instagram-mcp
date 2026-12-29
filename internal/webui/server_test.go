package webui_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/analytics"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/authserver"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/drafts"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/internal/webui"
)

type testQuotaReleaser struct {
	ledger *quota.Ledger
}

func (r testQuotaReleaser) Release(ctx context.Context, opID string) error {
	return r.ledger.ApplyPhase(ctx, opID, domain.CANCELLED)
}

type stubTokenVerifier struct {
	tokens map[string]struct {
		principal authserver.Principal
		scopes    authserver.Scopes
	}
}

func (v *stubTokenVerifier) Verify(_ context.Context, rawToken string) (authserver.Principal, authserver.Scopes, error) {
	if v == nil {
		return authserver.Principal{}, nil, authserver.ErrInvalidToken
	}
	entry, ok := v.tokens[rawToken]
	if !ok {
		return authserver.Principal{}, nil, authserver.ErrInvalidToken
	}
	return entry.principal, entry.scopes, nil
}

type studioTestHarness struct {
	t           *testing.T
	db          *testkit.DB
	clk         *testkit.Clock
	idg         *testkit.IDGen
	reg         *obs.SecretRegistry
	auditLog    *audit.Log
	opsSvc      *ops.Service
	draftStore  *drafts.Store
	analyticsSt *analytics.Store
	memHost     *media.MemHost
	stager      *media.Stager
	sched       *jobs.Scheduler
	decider     *confirm.StudioDecider
	sessions    *authserver.SessionStore
	verifier    *stubTokenVerifier
	csrfKey     []byte
	daemonTok   string
	mux         *http.ServeMux
	srv         *webui.Server
}

type harnessOpts struct {
	mode        string
	readOnly    bool
	dryRun      bool
	pdfRenderer webui.PDFMediaKitRenderer
	sseOpts     []webui.SSEOption
}

func newStudioHarness(t *testing.T, opts harnessOpts) *studioTestHarness {
	t.Helper()
	if opts.mode == "" {
		opts.mode = "daemon"
	}

	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	idg := testkit.SeqIDGen()
	reg := obs.NewSecretRegistry()
	auditLog := audit.NewLog(db.DB, audit.WithClock(clk), audit.WithRegistry(reg))
	ledger := quota.NewLedger(db.DB, clk, idg, nil)
	opsSvc := ops.New(db.DB, clk, idg, testQuotaReleaser{ledger: ledger})
	draftStore := drafts.NewStore(db.DB, drafts.WithClock(clk), drafts.WithIDGen(idg))
	analyticsSt := analytics.NewStore(db.DB, clk, idg)
	memHost := media.NewMemHost("https://media.example.test", clk)
	prober := media.NewProber(nil, clk)
	stager := media.NewStager(db.DB, memHost, prober, nil, clk, idg)
	sched := jobs.New(db.DB, clk, idg, jobs.DefaultConfig())
	sched.Register(jobs.KindExecuteApproved, func(context.Context, jobs.Record) jobs.Result { return jobs.Done() })
	sched.Register(jobs.KindPublishScheduled, func(context.Context, jobs.Record) jobs.Result { return jobs.Done() })
	sched.Register(jobs.Kind(analytics.JobKindAnalyticsSnapshot), func(context.Context, jobs.Record) jobs.Result { return jobs.Done() })

	codec := confirm.NewStateCodec(bytes.Repeat([]byte{0x42}, 32))
	decider := &confirm.StudioDecider{
		DB:         db.DB,
		Ops:        opsSvc,
		Jobs:       sched,
		Audit:      auditLog,
		Clock:      clk,
		GrantCodec: &codec,
	}

	csrfKey := bytes.Repeat([]byte{0x24}, 32)
	daemonTok := "test_daemon_bearer_secret_1234567890"
	var sessStore *authserver.SessionStore
	var verifier *stubTokenVerifier
	publicURL := ""
	daemonPort := 8765
	if opts.mode == "remote" {
		publicURL = "https://studio.example.test"
		daemonPort = 0
		sessStore = authserver.NewSessionStore(db.DB, clk, publicURL, reg)
		verifier = &stubTokenVerifier{
			tokens: map[string]struct {
				principal authserver.Principal
				scopes    authserver.Scopes
			}{
				"oauth_bearer_alice": {
					principal: authserver.Principal{ID: "prn_alice", Subject: "alice"},
					scopes:    authserver.Scopes{authserver.ScopeMCP},
				},
			},
		}
	}

	sse := webui.NewSSEBroker(clk, opts.sseOpts...)
	mux := http.NewServeMux()
	srv := webui.Mount(mux, webui.Deps{
		Enabled:       true,
		Mode:          opts.mode,
		PublicURL:     publicURL,
		DaemonPort:    daemonPort,
		DaemonBearer:  func() []byte { return []byte(daemonTok) },
		ReadOnly:      opts.readOnly,
		DryRun:        opts.dryRun,
		DB:            db.DB,
		Ops:           opsSvc,
		Drafts:        draftStore,
		Analytics:     analyticsSt,
		Stager:        stager,
		MediaHost:     memHost,
		Jobs:          sched,
		StudioDecider: decider,
		Audit:         auditLog,
		Sessions:      sessStore,
		TokenVerifier: verifier,
		CSRFKey:       csrfKey,
		Clock:         clk,
		Secrets:       reg,
		SSE:           sse,
		PDFRenderer:   opts.pdfRenderer,
	})
	if srv == nil {
		t.Fatalf("webui.Mount returned nil for mode=%s", opts.mode)
	}

	return &studioTestHarness{
		t:           t,
		db:          db,
		clk:         clk,
		idg:         idg,
		reg:         reg,
		auditLog:    auditLog,
		opsSvc:      opsSvc,
		draftStore:  draftStore,
		analyticsSt: analyticsSt,
		memHost:     memHost,
		stager:      stager,
		sched:       sched,
		decider:     decider,
		sessions:    sessStore,
		verifier:    verifier,
		csrfKey:     csrfKey,
		daemonTok:   daemonTok,
		mux:         mux,
		srv:         srv,
	}
}

func (h *studioTestHarness) daemonLogin() (*http.Cookie, string) {
	h.t.Helper()
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8765/studio/auth/exchange", nil)
	req.Host = "127.0.0.1:8765"
	req.Header.Set("Authorization", "Bearer "+h.daemonTok)
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		h.t.Fatalf("daemonLogin status = %d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		h.t.Fatalf("unmarshal daemonLogin: %v", err)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		h.t.Fatalf("daemonLogin returned no cookie")
	}
	return cookies[0], out.CSRFToken
}

func (h *studioTestHarness) remoteLogin(principalID, subject string) (*http.Cookie, string) {
	h.t.Helper()
	raw, _, err := h.sessions.Create(context.Background(), authserver.Principal{ID: principalID, Subject: subject})
	if err != nil {
		h.t.Fatalf("sessions.Create: %v", err)
	}
	cookie := &http.Cookie{Name: h.sessions.CookieName(), Value: raw}
	req := httptest.NewRequest(http.MethodGet, "https://studio.example.test/api/v1/session", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		h.t.Fatalf("remoteLogin session status = %d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		h.t.Fatalf("unmarshal remoteLogin session: %v", err)
	}
	return cookie, out.CSRFToken
}

func (h *studioTestHarness) seedAccount(principalID, accountID, platform, handle string) {
	h.t.Helper()
	profile := "threads"
	if platform == analytics.PlatformInstagram {
		profile = "fb_login_page"
	}
	_, err := h.db.SQL().ExecContext(context.Background(), `
		INSERT INTO accounts (id, principal_id, platform, meta_user_id, handle, auth_profile, is_default, status)
		VALUES (?, ?, ?, ?, ?, ?, 1, 'active')
	`, accountID, principalID, platform, "meta_"+accountID, handle, profile)
	if err != nil {
		h.t.Fatalf("seedAccount: %v", err)
	}
}

func (h *studioTestHarness) doJSON(method, target string, body any, cookie *http.Cookie, csrf, bearer string) *httptest.ResponseRecorder {
	h.t.Helper()
	var rdr *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			h.t.Fatalf("marshal body: %v", err)
		}
		rdr = bytes.NewReader(b)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, target, rdr)
	if strings.HasPrefix(target, "http://127.0.0.1:8765") {
		req.Host = "127.0.0.1:8765"
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	return rec
}

func TestWebUI_DisabledReturns404(t *testing.T) {
	mux := http.NewServeMux()
	srv := webui.Mount(mux, webui.Deps{
		Enabled: false,
		Mode:    "daemon",
	})
	if srv != nil {
		t.Fatalf("Mount with Enabled=false returned non-nil Server")
	}
	for _, p := range []string{"/studio", "/api/v1/session", "/api/v1/approvals"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s status = %d, want 404 when disabled", p, rec.Code)
		}
	}
}

func TestWebUI_LocalModeRefused(t *testing.T) {
	if err := webui.ValidateMode("local", true); err == nil {
		t.Fatalf("ValidateMode(local, true) = nil, want error")
	}
	if err := webui.ValidateMode("local", false); err != nil {
		t.Fatalf("ValidateMode(local, false) = %v, want nil", err)
	}
	mux := http.NewServeMux()
	if srv := webui.Mount(mux, webui.Deps{Enabled: true, Mode: "local"}); srv != nil {
		t.Fatalf("Mount(mode=local) should return nil")
	}
}

func TestWebUI_SecurityHeadersAndCSP(t *testing.T) {
	h := newStudioHarness(t, harnessOpts{mode: "daemon"})
	rec := h.doJSON(http.MethodGet, "http://127.0.0.1:8765/studio", nil, nil, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /studio status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Security-Policy"); got != webui.StudioCSP {
		t.Fatalf("CSP = %q, want %q", got, webui.StudioCSP)
	}
	if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
		t.Fatalf("X-Frame-Options = %q, want DENY", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := rec.Header().Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("Referrer-Policy = %q, want no-referrer", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
}

func TestWebUI_SessionFlagsReadonlyDryRun(t *testing.T) {
	h := newStudioHarness(t, harnessOpts{mode: "daemon", readOnly: true, dryRun: true})
	cookie, csrf := h.daemonLogin()

	rec := h.doJSON(http.MethodGet, "http://127.0.0.1:8765/api/v1/session", nil, cookie, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/session status = %d, want 200", rec.Code)
	}
	var out struct {
		PrincipalID string          `json:"principal_id"`
		Mode        string          `json:"mode"`
		ReadOnly    bool            `json:"readonly"`
		DryRun      bool            `json:"dry_run"`
		CSRFToken   string          `json:"csrf_token"`
		Features    map[string]bool `json:"features"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal session: %v", err)
	}
	if out.PrincipalID != "local" || out.Mode != "daemon" || !out.ReadOnly || !out.DryRun || out.CSRFToken != csrf {
		t.Fatalf("unexpected session payload: %+v", out)
	}
	if !out.Features["calendar"] || !out.Features["approvals"] {
		t.Fatalf("expected calendar/approvals features enabled: %+v", out.Features)
	}

	// Ensure unused time import isn't needed if not referenced; touch time.Second cleanly.
	_ = time.Second
}
