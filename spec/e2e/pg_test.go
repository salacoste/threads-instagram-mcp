package e2e_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/authserver"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
	"github.com/salacoste/threads-instagram-mcp/internal/mcpserver"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

type remoteProc struct {
	cmd       *exec.Cmd
	stderrBuf *lockedBuffer
	exited    chan error
	publicURL string
	addr      string
}

func allocFreePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocFreePort: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func sha256Hex(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func seedRemotePublishDB(
	t *testing.T,
	dbURL string,
	principalID string,
	sessionCookie string,
	tokensByPublicURL map[string]string,
) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(ctx, dbURL)
	if err != nil {
		t.Fatalf("seed store.Open(%q): %v", dbURL, err)
	}
	defer func() { _ = db.Close() }()
	if err := store.Migrate(ctx, db); err != nil {
		t.Fatalf("seed store.Migrate: %v", err)
	}

	clk := clock.Real{}
	now := clk.Now().UTC()
	ids := idgen.NewULID(clk, nil)
	secReg := obs.NewSecretRegistry()

	kekRaw, err := base64.StdEncoding.DecodeString(testKEKBase64)
	if err != nil {
		t.Fatalf("decode testKEKBase64: %v", err)
	}
	env := secrets.NewEnvelope(secrets.StaticKEK("", kekRaw))
	toks := accounts.NewTokenStore(db, env, clk, secReg)
	reg := accounts.NewRegistry(db, toks, clk, ids)

	if _, err := db.SQL().ExecContext(ctx,
		`INSERT INTO principals (id, kind, subject, created_at) VALUES (?, 'remote', ?, ?)`,
		principalID, principalID, now.Format(time.RFC3339Nano),
	); err != nil {
		t.Fatalf("seed principal: %v", err)
	}

	acct, err := reg.UpsertAccount(ctx, accounts.UpsertAccountParams{
		PrincipalID:    principalID,
		Platform:       accounts.PlatformThreads,
		MetaUserID:     metafake.OneAccountID,
		Handle:         metafake.OneAccountHandle,
		AuthProfile:    accounts.AuthProfileThreadsOAuth,
		Status:         accounts.StatusActive,
		GrantExpiresAt: now.Add(90 * 24 * time.Hour),
	})
	if err != nil {
		t.Fatalf("seed UpsertAccount: %v", err)
	}
	if err := toks.Put(ctx, accounts.Token{
		AccountID:   acct.ID,
		Kind:        accounts.TokenKindLongLived,
		Value:       metafake.OneAccountToken,
		ExpiresAt:   now.Add(60 * 24 * time.Hour),
		RefreshedAt: now,
		Scopes: []string{
			accounts.ScopeThreadsBasic,
			accounts.ScopeThreadsContentPublish,
			accounts.ScopeThreadsReadReplies,
			accounts.ScopeThreadsManageMentions,
		},
		Source: accounts.TokenSourceOAuth,
	}); err != nil {
		t.Fatalf("seed token: %v", err)
	}

	expiresAt := now.Add(time.Hour).Format(time.RFC3339Nano)
	if _, err := db.SQL().ExecContext(ctx,
		`INSERT INTO as_sessions (session_hash, principal_id, subject, created_at, expires_at, revoked_at) VALUES (?, ?, ?, ?, ?, '')`,
		confirm.HashToken(sessionCookie), principalID, principalID, now.Format(time.RFC3339Nano), expiresAt,
	); err != nil {
		t.Fatalf("seed as_sessions: %v", err)
	}

	for pubURL, rawTok := range tokensByPublicURL {
		if _, err := db.SQL().ExecContext(ctx,
			`INSERT INTO oauth_tokens (token_hash, resource, scope, expires_at, principal_id, kind, client_id, family_id, family_expires_at, used_at, revoked_at)
			 VALUES (?, ?, 'mcp', ?, ?, 'access', 'e2e_client', 'fam_1', ?, '', '')`,
			sha256Hex(rawTok), authserver.ResourceURL(pubURL), expiresAt, principalID, expiresAt,
		); err != nil {
			t.Fatalf("seed oauth_tokens(%s): %v", pubURL, err)
		}
	}
}

func startRemoteBinary(
	t *testing.T,
	bin string,
	homeDir string,
	dbURL string,
	fakeURL string,
	port int,
	extraEnv ...string,
) *remoteProc {
	t.Helper()
	publicURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	cmd := exec.Command(bin,
		"serve",
		"--mode=remote",
		fmt.Sprintf("--port=%d", port),
		"--public-url="+publicURL,
		"--allow-insecure-public-url",
		"--db="+dbURL,
	)
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + homeDir,
		"THREADS_INSTAGRAM_MCP_KEK=" + testKEKBase64,
		"THREADS_INSTAGRAM_MCP_META_BASE_URL=" + fakeURL,
		"THREADS_INSTAGRAM_MCP_JOB_POLL_INTERVAL=100ms",
	}
	env = append(env, extraEnv...)
	cmd.Env = env

	stderrBuf := &lockedBuffer{}
	cmd.Stderr = stderrBuf
	exited := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start remote binary: %v", err)
	}
	go func() { exited <- cmd.Wait() }()
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	})

	addr := waitForListeningAddr(t, stderrBuf, exited)
	return &remoteProc{
		cmd:       cmd,
		stderrBuf: stderrBuf,
		exited:    exited,
		publicURL: publicURL,
		addr:      addr,
	}
}

func connectRemoteMCP(t *testing.T, publicURL, accessToken string) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "e2e-pg-client", Version: "v0.0.0"}, nil)
	rt := &http.Transport{}
	t.Cleanup(rt.CloseIdleConnections)
	tr := &mcp.StreamableClientTransport{
		Endpoint:             publicURL + "/mcp",
		HTTPClient:           &http.Client{Transport: &bearerRT{next: rt, token: accessToken}},
		DisableStandaloneSSE: true,
	}
	cs, err := client.Connect(ctx, tr, &mcp.ClientSessionOptions{ProtocolVersion: mcpserver.EraModern})
	if err != nil {
		t.Fatalf("MCP connect(%s): %v", publicURL, err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

type cookieRT struct {
	next   http.RoundTripper
	cookie *http.Cookie
}

func (c *cookieRT) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.AddCookie(c.cookie)
	return c.next.RoundTrip(clone)
}

func approveViaWebLink(t *testing.T, approvalURL, sessionCookie string) {
	t.Helper()
	rt := &http.Transport{}
	t.Cleanup(rt.CloseIdleConnections)
	browser := testkit.NewBrowser(t, testkit.WithHTTPTransport(&cookieRT{
		next:   rt,
		cookie: &http.Cookie{Name: "tim_as", Value: sessionCookie, Path: "/"},
	}))

	getResp := browser.Get(approvalURL)
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = HTTP %d: %s", approvalURL, getResp.StatusCode, string(browser.LastBody()))
	}
	form := browser.Form(getResp, "#approval")
	form.Fields.Set("action", "approve")
	actionURL, err := getResp.Request.URL.Parse(form.Action)
	if err != nil {
		t.Fatalf("parse form action %q: %v", form.Action, err)
	}
	postResp := browser.PostForm(actionURL.String(), form.Fields)
	if postResp.StatusCode != http.StatusOK {
		t.Fatalf("POST %s = HTTP %d: %s", actionURL.String(), postResp.StatusCode, string(browser.LastBody()))
	}
}

type fakeInspectSnapshot struct {
	Posts map[string][]struct {
		ID   string `json:"ID"`
		Text string `json:"Text"`
	} `json:"posts"`
}

func inspectFakePosts(t *testing.T, fakeURL string) fakeInspectSnapshot {
	t.Helper()
	resp, err := http.Get(fakeURL + "/__control/inspect") // #nosec G107 -- local test metafake server
	if err != nil {
		t.Fatalf("GET metafake inspect: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("metafake inspect status = %d, want 200", resp.StatusCode)
	}
	var snap fakeInspectSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		t.Fatalf("decode metafake inspect: %v", err)
	}
	return snap
}

func startFakeServerNow(t *testing.T, fakeBin string, now time.Time, seeds ...string) string {
	t.Helper()
	args := []string{
		"--addr=127.0.0.1:0",
		"--fake-now=" + now.UTC().Format(time.RFC3339),
	}
	for _, s := range seeds {
		args = append(args, "--seed="+s)
	}
	cmd := exec.Command(fakeBin, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("fake StdoutPipe: %v", err)
	}
	stderr := &lockedBuffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start fake binary: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})

	lineCh := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		if sc.Scan() {
			lineCh <- strings.TrimSpace(sc.Text())
		}
	}()
	select {
	case u := <-lineCh:
		if !strings.HasPrefix(u, "http://") {
			t.Fatalf("unexpected fake listen URL %q (stderr: %s)", u, stderr.String())
		}
		return u
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for fake binary URL (stderr: %s)", stderr.String())
		return ""
	}
}

func advanceFakeClock(t *testing.T, fakeURL string, d time.Duration) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"advance": d.String()})
	resp, err := http.Post(fakeURL+"/__control/clock", "application/json", bytes.NewReader(body)) // #nosec G107 -- local test metafake server
	if err != nil {
		t.Fatalf("POST metafake clock: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST metafake clock status = %d, want 200", resp.StatusCode)
	}
}

// T-18-02-5
// FR-120 AC1
func TestE2E_Remote_PostgresPublishJourney(t *testing.T) {
	bin := testkit.BuildBinary(t)
	fakeBin := buildFakeBinary(t)
	fakeURL := startFakeServerNow(t, fakeBin, time.Now().UTC(), "one-account")
	dbURL := testkit.DBURL(t)

	port := allocFreePort(t)
	publicURL := fmt.Sprintf("http://127.0.0.1:%d", port)

	const (
		principalID   = "pr_pg_journey"
		sessionCookie = "sess_pg_journey_cookie_01"
		accessToken   = "tok_pg_journey_access_01"
	)
	seedRemotePublishDB(t, dbURL, principalID, sessionCookie, map[string]string{
		publicURL: accessToken,
	})

	proc := startRemoteBinary(t, bin, t.TempDir(), dbURL, fakeURL, port)
	cs := connectRemoteMCP(t, publicURL, accessToken)

	const postText = "hello from remote postgres e2e journey"
	prep := callToolStructured(t, cs, "threads_post", map[string]any{
		"text": postText,
	})
	opID, _ := prep["op_id"].(string)
	approvalURL, _ := prep["approval_url"].(string)
	if opID == "" || approvalURL == "" {
		t.Fatalf("threads_post missing op_id or approval_url: %+v", prep)
	}

	approveViaWebLink(t, approvalURL, sessionCookie)

	deadline := time.Now().Add(20 * time.Second)
	var finalPhase string
	for time.Now().Before(deadline) {
		advanceFakeClock(t, fakeURL, 15*time.Second)
		got := callToolStructured(t, cs, "operation_get", map[string]any{"op_id": opID})
		finalPhase, _ = got["phase"].(string)
		if finalPhase == string(domain.PUBLISHED) {
			break
		}
		if finalPhase == string(domain.FAILED) {
			t.Fatalf("operation %s failed: %+v\nstderr:\n%s", opID, got, proc.stderrBuf.String())
		}
		time.Sleep(150 * time.Millisecond)
	}
	if finalPhase != string(domain.PUBLISHED) {
		t.Fatalf("operation %s final phase = %q, want PUBLISHED\nstderr:\n%s", opID, finalPhase, proc.stderrBuf.String())
	}

	snap := inspectFakePosts(t, fakeURL)
	posts := snap.Posts[metafake.OneAccountID]
	if len(posts) != 1 || posts[0].Text != postText {
		t.Fatalf("metafake posts = %+v, want 1 post with text %q", posts, postText)
	}

	// Verify rows live in the configured database (Postgres under unit-pg, SQLite otherwise).
	ctx := context.Background()
	verifyDB, err := store.Open(ctx, dbURL)
	if err != nil {
		t.Fatalf("verify store.Open: %v", err)
	}
	defer func() { _ = verifyDB.Close() }()
	if verifyDB.Dialect() != testkit.Dialect() {
		t.Fatalf("verifyDB.Dialect() = %q, want %q", verifyDB.Dialect(), testkit.Dialect())
	}
	opRow, err := verifyDB.Operations().Get(ctx, opID)
	if err != nil {
		t.Fatalf("verify Operations().Get(%s): %v", opID, err)
	}
	if opRow.Phase != domain.PUBLISHED || opRow.MediaID != posts[0].ID {
		t.Fatalf("DB op = %+v, want phase=PUBLISHED media_id=%q", opRow, posts[0].ID)
	}
	auditEntries, firstBad, err := audit.Verify(ctx, verifyDB)
	if err != nil || firstBad != 0 || auditEntries == 0 {
		t.Fatalf("audit.Verify = (%d, %d, %v), want (>0, 0, nil)", auditEntries, firstBad, err)
	}

	_ = proc.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case err := <-proc.exited:
		if err != nil {
			t.Fatalf("remote binary exit after SIGTERM: %v\nstderr:\n%s", err, proc.stderrBuf.String())
		}
	case <-time.After(shutdownDeadline):
		t.Fatalf("remote binary did not exit cleanly after SIGTERM")
	}
}

// T-18-03-5
// FR-121 AC1
func TestE2E_Remote_TwoInstancesOneDB_NoDuplicatePublish(t *testing.T) {
	bin := testkit.BuildBinary(t)
	fakeBin := buildFakeBinary(t)
	fakeURL := startFakeServerNow(t, fakeBin, time.Now().UTC(), "one-account")
	dbURL := testkit.DBURL(t)

	portA := allocFreePort(t)
	portB := allocFreePort(t)
	pubA := fmt.Sprintf("http://127.0.0.1:%d", portA)
	pubB := fmt.Sprintf("http://127.0.0.1:%d", portB)

	const (
		principalID   = "pr_multi_e2e"
		sessionCookie = "sess_multi_e2e_cookie_01"
		tokA          = "tok_multi_e2e_inst_a"
		tokB          = "tok_multi_e2e_inst_b"
		totalPosts    = 20
	)
	seedRemotePublishDB(t, dbURL, principalID, sessionCookie, map[string]string{
		pubA: tokA,
		pubB: tokB,
	})

	// Use a short lease (3s) so if Instance A is SIGKILLed while holding a lease,
	// Instance B reclaims and finishes the remaining posts promptly within the test budget.
	procA := startRemoteBinary(t, bin, t.TempDir(), dbURL, fakeURL, portA, "THREADS_INSTAGRAM_MCP_JOB_LEASE=3s")
	procB := startRemoteBinary(t, bin, t.TempDir(), dbURL, fakeURL, portB, "THREADS_INSTAGRAM_MCP_JOB_LEASE=3s")

	csA := connectRemoteMCP(t, pubA, tokA)
	csB := connectRemoteMCP(t, pubB, tokB)

	// Schedule all 20 posts for the exact same run_at in the near future so both instances race on them.
	runAt := time.Now().UTC().Add(4 * time.Second).Format(time.RFC3339)
	opIDs := make([]string, 0, totalPosts)
	wantTexts := make(map[string]bool, totalPosts)
	for i := 0; i < totalPosts; i++ {
		text := fmt.Sprintf("multi-instance-scheduled-post-%02d", i)
		wantTexts[text] = true
		cs := csA
		if i%2 == 1 {
			cs = csB
		}
		prep := callToolStructured(t, cs, "threads_post", map[string]any{
			"text":        text,
			"schedule_at": runAt,
		})
		opID, _ := prep["op_id"].(string)
		approvalURL, _ := prep["approval_url"].(string)
		if opID == "" || approvalURL == "" {
			t.Fatalf("post %d threads_post missing op_id/approval_url: %+v", i, prep)
		}
		approveViaWebLink(t, approvalURL, sessionCookie)
		opIDs = append(opIDs, opID)
	}

	// Wait until at least 5 posts have been published, then SIGKILL instance A mid-run.
	// Advance metafake's virtual clock periodically via /__control/clock so containers become FINISHED.
	killedA := false
	killDeadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(killDeadline) {
		advanceFakeClock(t, fakeURL, 15*time.Second)
		snap := inspectFakePosts(t, fakeURL)
		if len(snap.Posts[metafake.OneAccountID]) >= 5 {
			if err := procA.cmd.Process.Kill(); err != nil {
				t.Fatalf("SIGKILL instance A: %v", err)
			}
			<-procA.exited
			killedA = true
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if !killedA {
		t.Fatalf("never observed >=5 published posts before SIGKILL timeout\nA stderr:\n%s\nB stderr:\n%s",
			procA.stderrBuf.String(), procB.stderrBuf.String())
	}

	// Wait until Instance B finishes publishing all 20 operations.
	ctx := context.Background()
	verifyDB, err := store.Open(ctx, dbURL)
	if err != nil {
		t.Fatalf("verifyDB Open: %v", err)
	}
	defer func() { _ = verifyDB.Close() }()

	doneDeadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(doneDeadline) {
		advanceFakeClock(t, fakeURL, 15*time.Second)
		published := 0
		for _, id := range opIDs {
			op, err := verifyDB.Operations().Get(ctx, id)
			if err != nil {
				t.Fatalf("verifyDB Get(%s): %v", id, err)
			}
			if op.Phase == domain.FAILED {
				t.Fatalf("operation %s entered FAILED: %s\nB stderr:\n%s", id, op.ErrorJSON, procB.stderrBuf.String())
			}
			if op.Phase == domain.PUBLISHED {
				published++
			}
		}
		if published == totalPosts {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}

	// Verify every operation is PUBLISHED and has a distinct media_id.
	seenMedia := make(map[string]string, totalPosts)
	for _, id := range opIDs {
		op, err := verifyDB.Operations().Get(ctx, id)
		if err != nil {
			t.Fatalf("final Get(%s): %v", id, err)
		}
		if op.Phase != domain.PUBLISHED {
			t.Fatalf("operation %s phase = %s, want PUBLISHED\nA stderr:\n%s\nB stderr:\n%s",
				id, op.Phase, procA.stderrBuf.String(), procB.stderrBuf.String())
		}
		if op.MediaID == "" {
			t.Fatalf("operation %s has empty media_id", id)
		}
		if prevOp, dup := seenMedia[op.MediaID]; dup {
			t.Fatalf("duplicate media_id %q shared by %s and %s", op.MediaID, prevOp, id)
		}
		seenMedia[op.MediaID] = id
	}

	// Verify metafake has EXACTLY 20 distinct posts matching every scheduled text.
	snap := inspectFakePosts(t, fakeURL)
	posts := snap.Posts[metafake.OneAccountID]
	if len(posts) != totalPosts {
		t.Fatalf("metafake post count = %d, want %d (posts=%+v)", len(posts), totalPosts, posts)
	}
	seenTexts := make(map[string]int, totalPosts)
	for _, p := range posts {
		seenTexts[p.Text]++
	}
	for text := range wantTexts {
		if seenTexts[text] != 1 {
			t.Errorf("post %q count in metafake = %d, want 1", text, seenTexts[text])
		}
	}

	_ = procB.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case err := <-procB.exited:
		if err != nil {
			t.Fatalf("instance B exit after SIGTERM: %v\nstderr:\n%s", err, procB.stderrBuf.String())
		}
	case <-time.After(shutdownDeadline):
		t.Fatalf("instance B did not exit cleanly after SIGTERM")
	}
}
