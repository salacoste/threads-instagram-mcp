package mcp_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/analytics"
	"github.com/salacoste/threads-instagram-mcp/internal/analytics/pdf"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/authserver"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/drafts"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/internal/webui"
)

func TestMCP_Wave10_WebStudio_EndToEnd(t *testing.T) {
	t.Run("disabled_returns_404_and_local_mode_rejected", func(t *testing.T) {
		mux := http.NewServeMux()
		if srv := webui.Mount(mux, webui.Deps{Enabled: false, Mode: "daemon"}); srv != nil {
			t.Fatal("expected nil Server when Enabled=false")
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8765/studio", nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET /studio when disabled = %d, want 404", rec.Code)
		}

		if err := webui.ValidateMode("local", true); err == nil {
			t.Fatal("ValidateMode(local, true) succeeded, want error")
		}
		if srv := webui.Mount(mux, webui.Deps{Enabled: true, Mode: "local"}); srv != nil {
			t.Fatal("Mount allowed --mode=local with Enabled=true")
		}
	})

	t.Run("daemon_csp_auth_csrf_bearer_403_studio_decider_and_pdf_download", func(t *testing.T) {
		ctx := context.Background()
		clk := testkit.FixedClock(testkit.T0)
		tdb := testkit.NewDB(t, store.WithClock(clk))
		idg := testkit.SeqIDGen()
		secReg := obs.NewSecretRegistry()

		kek := secrets.StaticKEK("k1", bytes.Repeat([]byte{0x33}, secrets.KEKSize))
		vault := secrets.NewVault(tdb.DB, secrets.NewEnvelope(kek), clk)
		auditLog := audit.NewLog(tdb.DB, audit.WithClock(clk), audit.WithRegistry(secReg))
		sched := jobs.New(tdb.DB, clk, idg, jobs.DefaultConfig())
		sched.Register(jobs.KindExecuteApproved, func(context.Context, jobs.Record) jobs.Result { return jobs.Done() })
		sched.Register(jobs.KindPublishScheduled, func(context.Context, jobs.Record) jobs.Result { return jobs.Done() })
		opsSvc := ops.New(tdb.DB, clk, idg, nil)
		draftsStore := drafts.NewStore(tdb.DB, drafts.WithClock(clk))
		analyticsStore := analytics.NewStore(tdb.DB, clk, idg)

		csrfKey := bytes.Repeat([]byte{0x44}, 32)
		grantCodec := confirm.NewStateCodec(bytes.Repeat([]byte{0x55}, 32))
		decider := &confirm.StudioDecider{
			DB:         tdb.DB,
			Ops:        opsSvc,
			Jobs:       sched,
			Audit:      auditLog,
			Clock:      clk,
			GrantCodec: &grantCodec,
		}
		pdfRenderer := pdf.NewFPDFRenderer()
		studioPDF := webui.PDFMediaKitRendererFunc(func(rCtx context.Context, kit analytics.MediaKit) ([]byte, error) {
			var buf bytes.Buffer
			if _, err := pdfRenderer.Render(rCtx, pdf.RenderInput{Kit: kit}, &buf); err != nil {
				return nil, err
			}
			return buf.Bytes(), nil
		})

		daemonBearer := "daemon_secret_bearer_token_wave10"
		mux := http.NewServeMux()
		studioSrv := webui.Mount(mux, webui.Deps{
			Enabled:       true,
			Mode:          "daemon",
			DaemonPort:    8765,
			DaemonBearer:  func() []byte { return []byte(daemonBearer) },
			DB:            tdb.DB,
			Ops:           opsSvc,
			Drafts:        draftsStore,
			Analytics:     analyticsStore,
			Jobs:          sched,
			StudioDecider: decider,
			Audit:         auditLog,
			CSRFKey:       csrfKey,
			Vault:         vault,
			Clock:         clk,
			Secrets:       secReg,
			PDFRenderer:   studioPDF,
		})
		if studioSrv == nil {
			t.Fatal("webui.Mount returned nil")
		}

		// 1. GET /studio returns 200 with strict CSP & security headers.
		shellRec := httptest.NewRecorder()
		mux.ServeHTTP(shellRec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8765/studio", nil))
		if shellRec.Code != http.StatusOK {
			t.Fatalf("GET /studio status = %d, want 200", shellRec.Code)
		}
		if got := shellRec.Header().Get("Content-Security-Policy"); got != webui.StudioCSP {
			t.Errorf("CSP = %q, want %q", got, webui.StudioCSP)
		}
		if got := shellRec.Header().Get("X-Frame-Options"); got != "DENY" {
			t.Errorf("X-Frame-Options = %q, want DENY", got)
		}
		if got := shellRec.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("Cache-Control = %q, want no-store", got)
		}

		// 2. Mint 60s bootstrap code and exchange for HttpOnly session cookie.
		bootReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8765/studio/auth/bootstrap", nil)
		bootReq.Header.Set("Authorization", "Bearer "+daemonBearer)
		bootRec := httptest.NewRecorder()
		mux.ServeHTTP(bootRec, bootReq)
		if bootRec.Code != http.StatusOK {
			t.Fatalf("POST /studio/auth/bootstrap = %d body=%s", bootRec.Code, bootRec.Body.String())
		}
		var bootOut struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(bootRec.Body.Bytes(), &bootOut); err != nil || bootOut.Code == "" {
			t.Fatalf("decode bootstrap response: err=%v body=%s", err, bootRec.Body.String())
		}

		exBody, _ := json.Marshal(map[string]string{"code": bootOut.Code})
		exReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8765/studio/auth/exchange", bytes.NewReader(exBody))
		exReq.Header.Set("Content-Type", "application/json")
		exReq.Header.Set("Origin", "http://127.0.0.1:8765")
		exRec := httptest.NewRecorder()
		mux.ServeHTTP(exRec, exReq)
		if exRec.Code != http.StatusOK {
			t.Fatalf("POST /studio/auth/exchange = %d body=%s", exRec.Code, exRec.Body.String())
		}
		var sessCookie *http.Cookie
		for _, ck := range exRec.Result().Cookies() {
			if ck.Name == webui.StudioSessionCookieName {
				sessCookie = ck
				break
			}
		}
		if sessCookie == nil || !sessCookie.HttpOnly {
			t.Fatalf("expected HttpOnly %s cookie, got %+v", webui.StudioSessionCookieName, exRec.Result().Cookies())
		}

		// Fetch CSRF token from GET /api/v1/session.
		sessReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8765/api/v1/session", nil)
		sessReq.AddCookie(sessCookie)
		sessRec := httptest.NewRecorder()
		mux.ServeHTTP(sessRec, sessReq)
		if sessRec.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/session = %d body=%s", sessRec.Code, sessRec.Body.String())
		}
		var sessOut struct {
			PrincipalID string `json:"principal_id"`
			CSRFToken   string `json:"csrf_token"`
		}
		if err := json.Unmarshal(sessRec.Body.Bytes(), &sessOut); err != nil || sessOut.CSRFToken == "" {
			t.Fatalf("decode session: err=%v body=%s", err, sessRec.Body.String())
		}

		// 3. Prepare an operation; Bearer self-approval MUST return 403!
		op, err := opsSvc.Prepare(ctx, ops.PrepareInput{
			Principal: "local",
			AccountID: "acct_studio",
			Intent:    domain.PostIntent{Text: "Studio approval integration test"},
			Preview:   "Studio approval integration test",
		})
		if err != nil {
			t.Fatalf("opsSvc.Prepare: %v", err)
		}
		decPayload, _ := json.Marshal(map[string]any{
			"decision":        "approve",
			"expected_digest": op.PayloadDigest,
		})

		bearerReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8765/api/v1/approvals/"+op.ID+"/decision", bytes.NewReader(decPayload))
		bearerReq.Header.Set("Content-Type", "application/json")
		bearerReq.Header.Set("Authorization", "Bearer "+daemonBearer)
		bearerRec := httptest.NewRecorder()
		mux.ServeHTTP(bearerRec, bearerReq)
		if bearerRec.Code != http.StatusForbidden {
			t.Fatalf("Bearer self-approval status = %d, want 403 (body=%s)", bearerRec.Code, bearerRec.Body.String())
		}

		// 4. Missing X-CSRF-Token on cookie mutation MUST return 403!
		noCSRFReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8765/api/v1/approvals/"+op.ID+"/decision", bytes.NewReader(decPayload))
		noCSRFReq.Header.Set("Content-Type", "application/json")
		noCSRFReq.AddCookie(sessCookie)
		noCSRFRec := httptest.NewRecorder()
		mux.ServeHTTP(noCSRFRec, noCSRFReq)
		if noCSRFRec.Code != http.StatusForbidden {
			t.Fatalf("missing CSRF token status = %d, want 403", noCSRFRec.Code)
		}

		// 5. Human cookie + CSRF approve executes via confirm.StudioDecider.
		okReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8765/api/v1/approvals/"+op.ID+"/decision", bytes.NewReader(decPayload))
		okReq.Header.Set("Content-Type", "application/json")
		okReq.Header.Set("Origin", "http://127.0.0.1:8765")
		okReq.Header.Set("X-CSRF-Token", sessOut.CSRFToken)
		okReq.AddCookie(sessCookie)
		okRec := httptest.NewRecorder()
		mux.ServeHTTP(okRec, okReq)
		if okRec.Code != http.StatusOK {
			t.Fatalf("human cookie+CSRF approve status = %d, want 200 (body=%s)", okRec.Code, okRec.Body.String())
		}
		gotOp, err := tdb.DB.Operations().Get(ctx, op.ID)
		if err != nil {
			t.Fatalf("get op after approve: %v", err)
		}
		if gotOp.Phase != domain.APPROVED || gotOp.ConfirmChannel != string(confirm.ChannelWebStudio) {
			t.Fatalf("op after StudioDecider = phase:%s channel:%s, want APPROVED/web_studio", gotOp.Phase, gotOp.ConfirmChannel)
		}

		// 6. Seed an analytics snapshot and download PDF Media Kit (application/pdf).
		if err := analyticsStore.Insert(ctx, analytics.Snapshot{
			ID:             "snap_studio_1",
			PrincipalID:    "local",
			AccountID:      "acct_studio",
			Platform:       "threads",
			CapturedAt:     clk.Now().UTC(),
			FollowersCount: 4200,
			MediaCount:     25,
		}); err != nil {
			t.Fatalf("analyticsStore.Insert: %v", err)
		}
		pdfReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8765/api/v1/analytics/media-kit?format=pdf", nil)
		pdfReq.AddCookie(sessCookie)
		pdfRec := httptest.NewRecorder()
		mux.ServeHTTP(pdfRec, pdfReq)
		if pdfRec.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/analytics/media-kit?format=pdf = %d body=%s", pdfRec.Code, pdfRec.Body.String())
		}
		if ct := pdfRec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/pdf") {
			t.Errorf("PDF Content-Type = %q, want application/pdf", ct)
		}
		if !bytes.HasPrefix(pdfRec.Body.Bytes(), []byte("%PDF-1.")) {
			t.Fatalf("PDF response does not start with %%PDF-1. (len=%d)", pdfRec.Body.Len())
		}
	})

	t.Run("sse_principal_isolation_in_remote_mode", func(t *testing.T) {
		ctx := context.Background()
		clk := testkit.FixedClock(testkit.T0)
		tdb := testkit.NewDB(t, store.WithClock(clk))
		secReg := obs.NewSecretRegistry()
		pubURL := "https://studio.example.test"
		sessions := authserver.NewSessionStore(tdb.DB, clk, pubURL, secReg)

		tokA, _, err := sessions.Create(ctx, authserver.Principal{ID: "principal_alice"})
		if err != nil {
			t.Fatalf("create session A: %v", err)
		}
		tokB, _, err := sessions.Create(ctx, authserver.Principal{ID: "principal_bob"})
		if err != nil {
			t.Fatalf("create session B: %v", err)
		}

		mux := http.NewServeMux()
		studioSrv := webui.Mount(mux, webui.Deps{
			Enabled:   true,
			Mode:      "remote",
			PublicURL: pubURL,
			DB:        tdb.DB,
			Sessions:  sessions,
			CSRFKey:   bytes.Repeat([]byte{0x66}, 32),
			Clock:     clk,
			Secrets:   secReg,
		})
		if studioSrv == nil {
			t.Fatal("webui.Mount(remote) returned nil")
		}

		tsHTTP := httptest.NewServer(mux)
		t.Cleanup(tsHTTP.Close)

		openSSE := func(sessTok string) (*http.Response, context.CancelFunc) {
			sCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			req, err := http.NewRequestWithContext(sCtx, http.MethodGet, tsHTTP.URL+"/api/v1/events", nil)
			if err != nil {
				cancel()
				t.Fatalf("NewRequest: %v", err)
			}
			req.AddCookie(&http.Cookie{Name: sessions.CookieName(), Value: sessTok})
			resp, err := tsHTTP.Client().Do(req)
			if err != nil {
				cancel()
				t.Fatalf("GET /api/v1/events: %v", err)
			}
			if resp.StatusCode != http.StatusOK {
				_ = resp.Body.Close()
				cancel()
				t.Fatalf("SSE status = %d, want 200", resp.StatusCode)
			}
			return resp, cancel
		}

		respA, cancelA := openSSE(tokA)
		defer func() {
			cancelA()
			_ = respA.Body.Close()
		}()
		respB, cancelB := openSSE(tokB)
		defer func() {
			cancelB()
			_ = respB.Body.Close()
		}()

		// Give subscribers a brief moment to register, then publish one event for Alice and one for Bob.
		time.Sleep(50 * time.Millisecond)
		studioSrv.SSE().Publish("principal_alice", "approval.updated", map[string]any{"op_id": "op_alice_only"})
		studioSrv.SSE().Publish("principal_bob", "approval.updated", map[string]any{"op_id": "op_bob_only"})

		readUntilData := func(resp *http.Response) string {
			sc := bufio.NewScanner(resp.Body)
			for sc.Scan() {
				line := sc.Text()
				if strings.HasPrefix(line, "data:") {
					return line
				}
			}
			return ""
		}

		dataA := readUntilData(respA)
		dataB := readUntilData(respB)

		if !strings.Contains(dataA, "op_alice_only") || strings.Contains(dataA, "op_bob_only") {
			t.Errorf("principal_alice SSE data = %q, want only op_alice_only", dataA)
		}
		if !strings.Contains(dataB, "op_bob_only") || strings.Contains(dataB, "op_alice_only") {
			t.Errorf("principal_bob SSE data = %q, want only op_bob_only", dataB)
		}
	})
}
