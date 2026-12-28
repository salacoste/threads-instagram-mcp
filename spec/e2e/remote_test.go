package e2e_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/authserver"
	"github.com/salacoste/threads-instagram-mcp/internal/config"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/mcpserver"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/graph"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/internal/transport"
	"github.com/salacoste/threads-instagram-mcp/internal/webhook"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

const testKEKBase64 = "ERERERERERERERERERERERERERERERERERERERERERE="

// T-11-02-1
// FR-010 AC4
func TestE2E_Remote_StartupGuards(t *testing.T) {
	testkit.NoNetwork(t)
	bin := testkit.BuildBinary(t)
	dir := t.TempDir()

	cases := []struct {
		name       string
		args       []string
		env        []string
		wantStderr string
	}{
		{
			name:       "missing_public_url",
			args:       []string{"serve", "--mode=remote", "--db-path=" + filepath.Join(dir, "r1.db")},
			env:        []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "THREADS_INSTAGRAM_MCP_KEK=" + testKEKBase64},
			wantStderr: "public_url",
		},
		{
			name:       "insecure_http_public_url",
			args:       []string{"serve", "--mode=remote", "--public-url=http://insecure.example", "--db-path=" + filepath.Join(dir, "r2.db")},
			env:        []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "THREADS_INSTAGRAM_MCP_KEK=" + testKEKBase64},
			wantStderr: "https",
		},
		{
			name:       "missing_kek",
			args:       []string{"serve", "--mode=remote", "--public-url=https://mcp.example.test", "--db-path=" + filepath.Join(dir, "r3.db")},
			env:        []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir},
			wantStderr: "KEK",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(bin, tc.args...)
			cmd.Env = tc.env
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			err := cmd.Run()
			var ee *exec.ExitError
			if !errors.As(err, &ee) || ee.ExitCode() != 2 {
				t.Fatalf("exit = %v (code %d), want exit code 2\nstderr:\n%s", err, cmd.ProcessState.ExitCode(), stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.wantStderr) {
				t.Fatalf("stderr = %q, want substring %q", stderr.String(), tc.wantStderr)
			}
			if stdout.Len() != 0 {
				t.Fatalf("stdout must be empty on startup failure, got %q", stdout.String())
			}
		})
	}
}

// T-11-09-1
// T-11-09-2
// FR-085 AC1
// FR-085 AC2
func TestE2E_Daemon_BearerOriginHostAndRotate(t *testing.T) {
	testkit.NoNetwork(t)
	bin := testkit.BuildBinary(t)
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "daemon.db")
	baseEnv := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + dir,
		"THREADS_INSTAGRAM_MCP_KEK=" + testKEKBase64,
	}

	// 1. Non-loopback bind is refused with exit 2.
	refused := exec.Command(bin, "serve", "--mode=daemon", "--bind=0.0.0.0", "--db-path="+dbPath)
	refused.Env = baseEnv
	var refErr bytes.Buffer
	refused.Stderr = &refErr
	err := refused.Run()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 2 {
		t.Fatalf("--bind=0.0.0.0 exit = %v, want exit 2\nstderr:\n%s", err, refErr.String())
	}
	if !strings.Contains(refErr.String(), "loopback") {
		t.Fatalf("stderr = %q, want mention of loopback", refErr.String())
	}

	// 2. Start daemon on loopback with ephemeral port (--port=0).
	cmd := exec.Command(bin, "serve", "--mode=daemon", "--port=0", "--db-path="+dbPath)
	cmd.Env = baseEnv
	stderrBuf := &lockedBuffer{}
	cmd.Stderr = stderrBuf
	exited := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start daemon: %v", err)
	}
	go func() { exited <- cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })

	// Wait for "http listening" log line containing 127.0.0.1:<port>.
	addr := waitForListeningAddr(t, stderrBuf, exited)
	if !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("daemon addr = %q, want 127.0.0.1:<port>", addr)
	}

	// 3. Read daemon bearer token via CLI `daemon token`.
	tok1 := runDaemonTokenCLI(t, bin, baseEnv, "--db-path="+dbPath)
	if len(tok1) != 43 {
		t.Fatalf("daemon token len = %d (%q), want 43", len(tok1), tok1)
	}

	mcpURL := "http://" + addr + "/mcp"
	loopbackTransport := &http.Transport{}
	t.Cleanup(loopbackTransport.CloseIdleConnections)
	rawClient := &http.Client{Timeout: 5 * time.Second, Transport: loopbackTransport}

	checkGuard := func(label, host, origin, secFetch, auth string, wantStatus int, wantReason string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, mcpURL, strings.NewReader(`{}`))
		if err != nil {
			t.Fatalf("%s: NewRequest: %v", label, err)
		}
		if host != "" {
			req.Host = host
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if secFetch != "" {
			req.Header.Set("Sec-Fetch-Site", secFetch)
		}
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := rawClient.Do(req)
		if err != nil {
			t.Fatalf("%s: Do: %v", label, err)
		}
		bodyBytes, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != wantStatus {
			t.Fatalf("%s: status = %d, want %d; body = %s", label, resp.StatusCode, wantStatus, string(bodyBytes))
		}
		var payload map[string]string
		if err := json.Unmarshal(bodyBytes, &payload); err != nil {
			t.Fatalf("%s: unmarshal %q: %v", label, string(bodyBytes), err)
		}
		if payload["reason"] != wantReason {
			t.Fatalf("%s: reason = %q, want %q", label, payload["reason"], wantReason)
		}
	}

	// 4. Verify Host, Origin, Sec-Fetch-Site, and Bearer rejections.
	checkGuard("missing_bearer", "", "", "", "", http.StatusUnauthorized, "bearer")
	checkGuard("wrong_bearer", "", "", "", "Bearer wrong_token_value", http.StatusUnauthorized, "bearer")
	checkGuard("evil_origin", "", "https://evil.example", "", "Bearer "+tok1, http.StatusForbidden, "origin")
	checkGuard("cross_site_no_origin", "", "", "cross-site", "Bearer "+tok1, http.StatusForbidden, "origin")
	checkGuard("dns_rebind_host", "evil.example:8765", "", "", "Bearer "+tok1, http.StatusForbidden, "host")

	// 5. Valid bearer over go-sdk MCP client works.
	callDiagnosticsWithBearer(t, mcpURL, tok1)

	// 6. Rotate daemon token while daemon is running; old bearer fails and new bearer succeeds.
	tok2 := runDaemonTokenCLI(t, bin, baseEnv, "--rotate", "--db-path="+dbPath)
	if tok2 == tok1 || len(tok2) != 43 {
		t.Fatalf("rotated token invalid: tok1=%q tok2=%q", tok1, tok2)
	}
	checkGuard("old_bearer_after_rotate", "", "", "", "Bearer "+tok1, http.StatusUnauthorized, "bearer")
	callDiagnosticsWithBearer(t, mcpURL, tok2)

	// 7. Graceful shutdown on SIGTERM and verify no bearer/KEK leaked to stderr.
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("SIGTERM daemon: %v", err)
	}
	select {
	case err := <-exited:
		if err != nil {
			t.Fatalf("daemon exit after SIGTERM: %v\nstderr:\n%s", err, stderrBuf.String())
		}
	case <-time.After(shutdownDeadline):
		t.Fatalf("daemon did not exit within %v\nstderr:\n%s", shutdownDeadline, stderrBuf.String())
	}

	logs := stderrBuf.String()
	for _, secret := range []string{tok1, tok2, testKEKBase64} {
		if strings.Contains(logs, secret) {
			t.Fatalf("secret leaked in daemon stderr logs!")
		}
	}
}

func waitForListeningAddr(t *testing.T, stderrBuf *lockedBuffer, exited <-chan error) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-exited:
			t.Fatalf("daemon exited early: %v\nstderr:\n%s", err, stderrBuf.String())
		default:
		}
		for _, line := range nonEmptyLines(stderrBuf.String()) {
			var rec map[string]any
			if json.Unmarshal([]byte(line), &rec) != nil {
				continue
			}
			if rec["msg"] == "http listening" {
				if addr, ok := rec["addr"].(string); ok && addr != "" {
					return addr
				}
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for http listening log\nstderr:\n%s", stderrBuf.String())
	return ""
}

func runDaemonTokenCLI(t *testing.T, bin string, env []string, extra ...string) string {
	t.Helper()
	args := append([]string{"daemon", "token"}, extra...)
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		t.Fatalf("daemon token %v failed: %v\nstderr:\n%s", extra, err, errBuf.String())
	}
	return strings.TrimSpace(out.String())
}

type bearerRT struct {
	next  http.RoundTripper
	token string
}

func (b *bearerRT) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set("Authorization", "Bearer "+b.token)
	return b.next.RoundTrip(clone)
}

func callDiagnosticsWithBearer(t *testing.T, mcpURL, token string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "e2e-daemon-client", Version: "v0.0.0"}, nil)
	rt := &http.Transport{}
	t.Cleanup(rt.CloseIdleConnections)
	tr := &mcp.StreamableClientTransport{
		Endpoint:             mcpURL,
		HTTPClient:           &http.Client{Transport: &bearerRT{next: rt, token: token}},
		DisableStandaloneSSE: true,
	}
	cs, err := client.Connect(ctx, tr, &mcp.ClientSessionOptions{ProtocolVersion: mcpserver.EraModern})
	if err != nil {
		t.Fatalf("MCP connect(%s): %v", mcpURL, err)
	}
	defer func() { _ = cs.Close() }()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "server_diagnostics", Arguments: map[string]any{}})
	if err != nil {
		t.Fatalf("CallTool(server_diagnostics): %v", err)
	}
	if res.IsError {
		t.Fatalf("server_diagnostics isError: %+v", res.StructuredContent)
	}
}

// stubPrincipalAuth is a deterministic synchronous authserver.Authenticator for L5 OAuth flow tests.
// It logs in whichever principal is set in nextPrincipal.
type stubPrincipalAuth struct {
	mu            sync.Mutex
	nextPrincipal authserver.Principal
}

func (a *stubPrincipalAuth) setPrincipal(p authserver.Principal) {
	a.mu.Lock()
	a.nextPrincipal = p
	a.mu.Unlock()
}

func (a *stubPrincipalAuth) Begin(http.ResponseWriter, *http.Request, authserver.PendingAuthz) {}

func (a *stubPrincipalAuth) Complete(*http.Request) (authserver.Principal, authserver.PendingAuthz, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.nextPrincipal, authserver.PendingAuthz{}, nil
}

// T-11-03-1
// T-11-07-1
// T-11-10-1
// T-13-04-11
// FR-080 AC1
// FR-081 AC1
// FR-019 AC1
// FR-092 AC1
// FR-092 AC2
// FR-092 AC3
// NFR-OBS-2
func TestE2E_Remote_OAuth21_PrincipalIsolation_Webhooks_Metrics(t *testing.T) {
	const (
		metricsToken  = "metrics_secret_tok_w3"
		verifyToken   = "verify_secret_tok_w3"
		webhookSecret = "webhook_app_secret_w3"
		aliceID       = "prn_alice_e2e"
		bobID         = "prn_bob_e2e"
	)

	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	idg := testkit.SeqIDGen()
	secReg := obs.NewSecretRegistry()
	secReg.Register(metricsToken)
	secReg.Register(verifyToken)
	secReg.Register(webhookSecret)

	mf := metafake.New(t)
	mf.Seed("two-accounts")
	thClient := threads.New(&graph.Client{
		Doer:  &http.Client{Transport: mf.RoundTripper()},
		Clock: clk,
	})

	kek := secrets.StaticKEK("", bytes.Repeat([]byte{0x42}, secrets.KEKSize))
	env := secrets.NewEnvelope(kek)
	toks := accounts.NewTokenStore(db.DB, env, clk, secReg)
	acctReg := accounts.NewRegistry(db.DB, toks, clk, idg)
	ledger := quota.NewLedger(db.DB, clk, idg, nil)
	auditLog := audit.NewLog(db.DB, audit.WithClock(clk), audit.WithRegistry(secReg))
	metrics, metricsHandler := obs.NewPrometheus()
	sched := jobs.New(db.DB, clk, idg, jobs.DefaultConfig())

	hmacKey := bytes.Repeat([]byte{0x55}, 32)
	stateCodec := confirm.NewStateCodec(hmacKey)
	gate := confirm.NewGate(hmacKey)
	codes := confirm.NewCodes(db.DB, clk, bytes.Repeat([]byte{0x66}, 32), secReg)
	opsSvc := ops.New(db.DB, clk, idg, nil, ops.WithCodes(codes))

	// Seed principals and their respective connected Threads accounts.
	ctx := context.Background()
	for _, p := range []struct {
		id, metaID, handle, tok string
	}{
		{aliceID, metafake.OneAccountID, "alice_e2e", metafake.OneAccountToken},
		{bobID, metafake.SecondAccountID, "bob_e2e", metafake.SecondAccountToken},
	} {
		if _, err := db.SQL().ExecContext(ctx,
			`INSERT INTO principals (id, kind, subject, created_at) VALUES (?, 'remote', ?, ?)`,
			p.id, p.id, testkit.T0.Format(time.RFC3339Nano),
		); err != nil {
			t.Fatalf("insert principal %s: %v", p.id, err)
		}
		acct, err := acctReg.UpsertAccount(ctx, accounts.UpsertAccountParams{
			PrincipalID:    p.id,
			Platform:       accounts.PlatformThreads,
			MetaUserID:     p.metaID,
			Handle:         p.handle,
			AuthProfile:    accounts.AuthProfileThreadsOAuth,
			Status:         accounts.StatusActive,
			GrantExpiresAt: testkit.T0.Add(60 * 24 * time.Hour),
		})
		if err != nil {
			t.Fatalf("UpsertAccount(%s): %v", p.handle, err)
		}
		if err := toks.Put(ctx, accounts.Token{
			AccountID:   acct.ID,
			Kind:        accounts.TokenKindLongLived,
			Value:       p.tok,
			ExpiresAt:   testkit.T0.Add(60 * 24 * time.Hour),
			RefreshedAt: testkit.T0,
			Scopes: []string{
				accounts.ScopeThreadsBasic,
				accounts.ScopeThreadsContentPublish,
				accounts.ScopeThreadsReadReplies,
				accounts.ScopeThreadsManageMentions,
			},
			Source: accounts.TokenSourceOAuth,
		}); err != nil {
			t.Fatalf("toks.Put(%s): %v", p.handle, err)
		}
	}

	// Build remote HTTP server around a late-bound publicURL (httptest.Server URL).
	var publicURL string
	mux := http.NewServeMux()
	httpSrv := httptest.NewServer(mux)
	t.Cleanup(httpSrv.Close)
	publicURL = httpSrv.URL

	linkIssuer := confirm.NewLinkIssuer(db.DB, clk, publicURL, secReg, confirm.WithLinkAudit(auditLog))
	mcpSrv, err := mcpserver.New(mcpserver.Options{
		Version: "v0.0.0-e2e",
		Commit:  "e2e0000",
		Config:  config.Config{Mode: "remote"},
		Clock:   clk,
		DB:      db.DB,
		Accounts: acctReg,
		Threads:  thClient,
		Ops:      opsSvc,
		Gate:     &gate,
		Codes:    codes,
		Quota:    ledger,
		Audit:    auditLog,
		PrincipalFromCtx: func(ctx context.Context) string {
			id, _ := authserver.PrincipalIDFrom(ctx)
			return id
		},
		PublicURL:  publicURL,
		LinkIssuer: linkIssuer,
		StateCodec: &stateCodec,
		Jobs:       sched,
		Metrics:    metrics,
	})
	if err != nil {
		t.Fatalf("mcpserver.New: %v", err)
	}

	sched.Register(jobs.KindWebhookProcess, webhook.NewProcessHandler(webhook.ProcessDeps{
		DB:     db.DB,
		Audit:  auditLog,
		Notify: mcpSrv,
		Clock:  clk,
		IDs:    idg,
	}))

	authStub := &stubPrincipalAuth{}
	asSrv := authserver.New(authserver.Config{
		PublicURL: publicURL,
		DB:        db.DB,
		Clock:     clk,
		IDs:       idg,
		Auth:      authStub,
		Audit:     auditLog,
		Registry:  secReg,
		Metrics:   metrics,
	})

	verifier := authserver.NewOpaqueVerifier(db.DB, clk, authserver.ResourceURL(publicURL), secReg)
	prmURL := authserver.PRMURL(publicURL)

	innerMux := http.NewServeMux()
	mcpHandler := transport.NewHTTP(innerMux, mcpSrv)

	asMux := http.NewServeMux()
	asSrv.Routes(asMux)
	mux.Handle("/.well-known/oauth-protected-resource", authserver.PRMHandler(publicURL, nil))
	mux.Handle("/.well-known/oauth-authorization-server", asMux)
	mux.Handle("/authorize", asMux)
	mux.Handle("/token", asMux)
	mux.Handle("/register", asMux)
	mux.Handle("/mcp", authserver.RSMiddleware(verifier, prmURL, mcpHandler))

	challengeH := webhook.NewChallengeHandlerWithMetrics(
		webhook.TokenSourceFunc(func(context.Context) (string, error) { return verifyToken, nil }),
		metrics,
	)
	postH := webhook.NewPostHandler(webhook.PostDeps{
		Secrets: webhook.SecretSourceFunc(func(context.Context, webhook.Platform) ([]byte, error) {
			return []byte(webhookSecret), nil
		}),
		Sink:    webhook.NewSink(db.DB, clk, sched, metrics),
		Audit:   auditLog,
		Clock:   clk,
		Metrics: metrics,
	})
	mux.HandleFunc("/webhooks/threads", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			challengeH.ServeHTTP(w, r)
		case http.MethodPost:
			postH.ServeHTTP(w, r)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
	mux.Handle("/metrics", obs.MetricsHandler("remote", metricsToken, metricsHandler))

	httpClient := httpSrv.Client()
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	// 1. Unauthenticated /mcp -> 401 with WWW-Authenticate resource_metadata.
	unauthResp, err := httpClient.Post(publicURL+"/mcp", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("unauth /mcp: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth /mcp status = %d, want 401", unauthResp.StatusCode)
	}
	if !strings.Contains(unauthResp.Header.Get("WWW-Authenticate"), prmURL) {
		t.Fatalf("WWW-Authenticate = %q, want resource_metadata %q", unauthResp.Header.Get("WWW-Authenticate"), prmURL)
	}

	// 2. PRM and AS metadata discovery.
	prmResp, err := httpClient.Get(prmURL)
	if err != nil || prmResp.StatusCode != http.StatusOK {
		t.Fatalf("GET PRM failed: resp=%v err=%v", prmResp, err)
	}
	var prmDoc authserver.PRMDocument
	if err := json.NewDecoder(prmResp.Body).Decode(&prmDoc); err != nil {
		t.Fatalf("decode PRM: %v", err)
	}
	_ = prmResp.Body.Close()
	if prmDoc.Resource != authserver.ResourceURL(publicURL) {
		t.Fatalf("PRM resource = %q, want %q", prmDoc.Resource, authserver.ResourceURL(publicURL))
	}

	// 3. DCR client registration + PKCE S256 OAuth 2.1 authorization_code + refresh rotation for Alice & Bob.
	redirectURI := "http://127.0.0.1:19999/callback"
	dcrBody := `{"client_name":"e2e-mcp-client","redirect_uris":["` + redirectURI + `"],"token_endpoint_auth_method":"none"}`
	regResp, err := httpClient.Post(publicURL+"/register", "application/json", strings.NewReader(dcrBody))
	if err != nil || regResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /register failed: resp=%v err=%v", regResp, err)
	}
	var regDoc struct {
		ClientID string `json:"client_id"`
	}
	if err := json.NewDecoder(regResp.Body).Decode(&regDoc); err != nil || regDoc.ClientID == "" {
		t.Fatalf("decode /register: %+v err=%v", regDoc, err)
	}
	_ = regResp.Body.Close()

	obtainTokens := func(principalID string) (accessTok, refreshTok string) {
		t.Helper()
		authStub.setPrincipal(authserver.Principal{ID: principalID, Subject: principalID})
		verifierStr := "abcdefghijklmnopqrstuvwxyz0123456789-._~ABCDE"
		challenge := authserver.ComputeS256(verifierStr)
		authURL := publicURL + "/authorize?" + url.Values{
			"client_id":             {regDoc.ClientID},
			"redirect_uri":          {redirectURI},
			"response_type":         {"code"},
			"code_challenge":        {challenge},
			"code_challenge_method": {"S256"},
			"resource":              {authserver.ResourceURL(publicURL)},
			"state":                 {"st_" + principalID},
			"scope":                 {"mcp"},
		}.Encode()
		aResp, err := httpClient.Get(authURL)
		if err != nil {
			t.Fatalf("GET /authorize(%s): %v", principalID, err)
		}
		_ = aResp.Body.Close()
		if aResp.StatusCode != http.StatusFound {
			t.Fatalf("GET /authorize(%s) status = %d, want 302", principalID, aResp.StatusCode)
		}
		loc, err := url.Parse(aResp.Header.Get("Location"))
		if err != nil {
			t.Fatalf("parse Location: %v", err)
		}
		code := loc.Query().Get("code")
		if code == "" || loc.Query().Get("iss") != publicURL {
			t.Fatalf("authorize redirect missing code or iss: %s", loc.String())
		}

		tResp, err := httpClient.PostForm(publicURL+"/token", url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {code},
			"client_id":     {regDoc.ClientID},
			"redirect_uri":  {redirectURI},
			"code_verifier": {verifierStr},
			"resource":      {authserver.ResourceURL(publicURL)},
		})
		if err != nil || tResp.StatusCode != http.StatusOK {
			t.Fatalf("POST /token(%s) failed: resp=%v err=%v", principalID, tResp, err)
		}
		var tokResp struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
		}
		if err := json.NewDecoder(tResp.Body).Decode(&tokResp); err != nil {
			t.Fatalf("decode /token: %v", err)
		}
		_ = tResp.Body.Close()
		if tokResp.AccessToken == "" || tokResp.RefreshToken == "" {
			t.Fatalf("empty tokens for %s: %+v", principalID, tokResp)
		}
		return tokResp.AccessToken, tokResp.RefreshToken
	}

	aliceAccess, aliceRefresh := obtainTokens(aliceID)
	bobAccess, _ := obtainTokens(bobID)

	// Verify refresh rotation issues a new working access token.
	rotResp, err := httpClient.PostForm(publicURL+"/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {aliceRefresh},
		"client_id":     {regDoc.ClientID},
		"resource":      {authserver.ResourceURL(publicURL)},
	})
	if err != nil || rotResp.StatusCode != http.StatusOK {
		t.Fatalf("refresh rotation failed: resp=%v err=%v", rotResp, err)
	}
	var rotDoc struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(rotResp.Body).Decode(&rotDoc); err != nil || rotDoc.AccessToken == "" {
		t.Fatalf("decode rotated token: %v", err)
	}
	_ = rotResp.Body.Close()
	aliceAccess = rotDoc.AccessToken

	// 4. Connect Alice and Bob MCP clients over RS-protected /mcp and verify principal isolation!
	connectRemote := func(tok string) *mcp.ClientSession {
		t.Helper()
		client := mcp.NewClient(&mcp.Implementation{Name: "e2e-remote-client", Version: "v0.0.0"}, nil)
		tr := &mcp.StreamableClientTransport{
			Endpoint:             publicURL + "/mcp",
			HTTPClient:           &http.Client{Transport: &bearerRT{next: http.DefaultTransport, token: tok}},
			DisableStandaloneSSE: true,
		}
		cs, err := client.Connect(ctx, tr, &mcp.ClientSessionOptions{ProtocolVersion: mcpserver.EraModern})
		if err != nil {
			t.Fatalf("remote MCP connect: %v", err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		return cs
	}

	csAlice := connectRemote(aliceAccess)
	csBob := connectRemote(bobAccess)

	aliceAccts := callToolStructured(t, csAlice, "accounts_list", map[string]any{})
	aliceItems, _ := aliceAccts["items"].([]any)
	if len(aliceItems) != 1 || aliceItems[0].(map[string]any)["handle"] != "alice_e2e" {
		t.Fatalf("Alice accounts_list = %+v, want only alice_e2e", aliceAccts)
	}
	aliceAcctID, _ := aliceItems[0].(map[string]any)["account_id"].(string)

	bobAccts := callToolStructured(t, csBob, "accounts_list", map[string]any{})
	bobItems, _ := bobAccts["items"].([]any)
	if len(bobItems) != 1 || bobItems[0].(map[string]any)["handle"] != "bob_e2e" {
		t.Fatalf("Bob accounts_list = %+v, want only bob_e2e", bobAccts)
	}

	// Alice prepares an operation; Bob cannot inspect or cancel it (returns not_found).
	aliceDry := callToolStructured(t, csAlice, "threads_post", map[string]any{"text": "Alice private draft", "dry_run": true})
	aliceOpID, _ := aliceDry["op_id"].(string)
	if aliceOpID == "" {
		t.Fatalf("expected Alice op_id, got %+v", aliceDry)
	}

	for _, tool := range []string{"operation_get", "operation_cancel"} {
		res, err := csBob.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: map[string]any{"op_id": aliceOpID}})
		if err != nil {
			t.Fatalf("Bob %s: %v", tool, err)
		}
		if !res.IsError {
			t.Fatalf("Bob %s on Alice op succeeded unexpectedly", tool)
		}
		errObj := decodeStructuredMap(t, res)["error"].(map[string]any)
		if errObj["kind"] != "not_found" {
			t.Fatalf("Bob %s error.kind = %v, want not_found", tool, errObj["kind"])
		}
	}

	// Bob passing Alice's account_id to threads_me gets not_found and makes 0 metafake calls!
	callsBefore := len(mf.Inspect().Calls())
	bobMeRes, err := csBob.CallTool(ctx, &mcp.CallToolParams{Name: "threads_me", Arguments: map[string]any{"account": aliceAcctID}})
	if err != nil {
		t.Fatalf("Bob threads_me: %v", err)
	}
	if !bobMeRes.IsError || decodeStructuredMap(t, bobMeRes)["error"].(map[string]any)["kind"] != "not_found" {
		t.Fatalf("Bob threads_me(aliceAcctID) = %+v, want not_found", bobMeRes.StructuredContent)
	}
	if len(mf.Inspect().Calls()) != callsBefore {
		t.Fatalf("metafake was called for Bob using Alice's account_id!")
	}

	// 5. Webhook verification challenge + signed POST /webhooks/threads -> scheduler -> inbox_list.
	chResp, err := httpClient.Get(publicURL + "/webhooks/threads?hub.mode=subscribe&hub.verify_token=" + verifyToken + "&hub.challenge=chk_12345")
	if err != nil || chResp.StatusCode != http.StatusOK {
		t.Fatalf("webhook challenge failed: resp=%v err=%v", chResp, err)
	}
	chBody, _ := io.ReadAll(chResp.Body)
	_ = chResp.Body.Close()
	if string(chBody) != "chk_12345" {
		t.Fatalf("challenge echo = %q, want chk_12345", string(chBody))
	}

	badCh, err := httpClient.Get(publicURL + "/webhooks/threads?hub.mode=subscribe&hub.verify_token=wrong&hub.challenge=chk")
	if err != nil || badCh.StatusCode != http.StatusForbidden {
		t.Fatalf("bad webhook challenge status = %v err=%v, want 403", badCh, err)
	}
	_ = badCh.Body.Close()

	// Deliver 4 distinct Threads webhook events for Alice (replies, mentions, publish, delete) + 1 duplicate replies!
	webhookPayloads := []string{
		`{"app_id":"app_1","topic":"threads","target_id":"` + metafake.OneAccountID + `","time":1796637600,"values":{"field":"replies","value":{"id":"wh_reply_1","text":"Nice post!","username":"commenter1"}}}`,
		`{"app_id":"app_1","topic":"threads","target_id":"` + metafake.OneAccountID + `","time":1796637660,"values":{"field":"mentions","value":{"id":"wh_mention_1","text":"Hey @alice_e2e","username":"commenter2"}}}`,
		`{"app_id":"app_1","topic":"threads","target_id":"` + metafake.OneAccountID + `","time":1796637720,"values":{"field":"publish","value":{"id":"wh_pub_1","text":"Published post","username":"alice_e2e"}}}`,
		`{"app_id":"app_1","topic":"threads","target_id":"` + metafake.OneAccountID + `","time":1796637780,"values":{"field":"delete","value":{"id":"wh_del_1"}}}`,
		`{"app_id":"app_1","topic":"threads","target_id":"` + metafake.OneAccountID + `","time":1796637600,"values":{"field":"replies","value":{"id":"wh_reply_1","text":"Nice post!","username":"commenter1"}}}`,
	}

	// Bad signature returns 401.
	badSigReq, _ := http.NewRequest(http.MethodPost, publicURL+"/webhooks/threads", strings.NewReader(webhookPayloads[0]))
	badSigReq.Header.Set("X-Hub-Signature-256", "sha256=0000000000000000000000000000000000000000000000000000000000000000")
	badSigResp, err := httpClient.Do(badSigReq)
	if err != nil || badSigResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad webhook sig status = %v err=%v, want 401", badSigResp, err)
	}
	_ = badSigResp.Body.Close()

	for i, body := range webhookPayloads {
		req, err := http.NewRequest(http.MethodPost, publicURL+"/webhooks/threads", strings.NewReader(body))
		if err != nil {
			t.Fatalf("webhook req %d: %v", i, err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Hub-Signature-256", signWebhook([]byte(body), []byte(webhookSecret)))
		resp, err := httpClient.Do(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("webhook delivery %d failed: resp=%v err=%v", i, resp, err)
		}
		_ = resp.Body.Close()
	}

	// Run webhook_process jobs.
	ran, err := sched.RunOnce(ctx)
	if err != nil {
		t.Fatalf("sched.RunOnce(webhook_process): %v", err)
	}
	if ran != 4 {
		t.Fatalf("webhook_process jobs ran = %d, want 4 (duplicate delivery deduplicated)", ran)
	}

	// Alice sees all 4 deduplicated items in inbox_list; Bob sees 0 items.
	aliceInbox := callToolStructured(t, csAlice, "inbox_list", map[string]any{})
	aliceInboxItems, _ := aliceInbox["items"].([]any)
	if len(aliceInboxItems) != 4 {
		t.Fatalf("Alice inbox_list len = %d, want 4 (%+v)", len(aliceInboxItems), aliceInbox)
	}
	bobInbox := callToolStructured(t, csBob, "inbox_list", map[string]any{})
	bobInboxItems, _ := bobInbox["items"].([]any)
	if len(bobInboxItems) != 0 {
		t.Fatalf("Bob inbox_list len = %d, want 0", len(bobInboxItems))
	}

	// 6. /metrics exposition: 401 without bearer, 200 with bearer, required families present, no secrets/IDs leaked.
	unauthMetrics, err := httpClient.Get(publicURL + "/metrics")
	if err != nil || unauthMetrics.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth /metrics status = %v err=%v, want 401", unauthMetrics, err)
	}
	_ = unauthMetrics.Body.Close()

	mReq, _ := http.NewRequest(http.MethodGet, publicURL+"/metrics", nil)
	mReq.Header.Set("Authorization", "Bearer "+metricsToken)
	mResp, err := httpClient.Do(mReq)
	if err != nil || mResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /metrics failed: resp=%v err=%v", mResp, err)
	}
	mBodyBytes, _ := io.ReadAll(mResp.Body)
	_ = mResp.Body.Close()
	mBody := string(mBodyBytes)
	if ct := mResp.Header.Get("Content-Type"); ct != obs.PrometheusContentType {
		t.Fatalf("/metrics Content-Type = %q, want %q", ct, obs.PrometheusContentType)
	}
	for _, family := range []string{
		"tim_auth_events_total",
		"tim_gate_decisions_total",
		"tim_http_requests_total",
		"tim_mcp_tool_calls_total",
		"tim_operations_total",
		"tim_webhook_deliveries_total",
	} {
		if !strings.Contains(mBody, "# TYPE "+family+" ") {
			t.Fatalf("/metrics missing family %q:\n%s", family, mBody)
		}
	}
	// Ensure zero principal IDs, handles, or secrets appear in /metrics output.
	for _, sensitive := range []string{aliceID, bobID, "alice_e2e", "bob_e2e", aliceAccess, bobAccess, metricsToken, verifyToken, webhookSecret} {
		if strings.Contains(mBody, sensitive) {
			t.Fatalf("sensitive string %q leaked into /metrics output!", sensitive)
		}
	}
}

func signWebhook(body, secret []byte) string {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func callToolStructured(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("CallTool(%s): %v", name, err)
	}
	if res.IsError {
		t.Fatalf("CallTool(%s) returned isError: %+v", name, res.StructuredContent)
	}
	return decodeStructuredMap(t, res)
}

func decodeStructuredMap(t *testing.T, res *mcp.CallToolResult) map[string]any {
	t.Helper()
	b, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structuredContent: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("unmarshal structuredContent: %v", err)
	}
	return out
}
