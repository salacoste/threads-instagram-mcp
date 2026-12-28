package e2e_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/authserver"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/inbox"
	"github.com/salacoste/threads-instagram-mcp/internal/mcpserver"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

func seedRemoteOAuthTokenAndIGAccount(
	t *testing.T,
	dbPath string,
	publicURL string,
	principalID string,
	bearerToken string,
	igUserID string,
	handle string,
	igToken string,
) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()
	if err := store.Migrate(ctx, db); err != nil {
		t.Fatalf("migrate db: %v", err)
	}

	now := time.Now().UTC()
	exp := now.Add(24 * time.Hour).Format(time.RFC3339Nano)

	if _, err := db.SQL().ExecContext(ctx, `
INSERT INTO principals (id, kind, subject, created_at)
VALUES (?, 'user', ?, ?)`,
		principalID, principalID, now.Format(time.RFC3339Nano),
	); err != nil {
		t.Fatalf("insert principal: %v", err)
	}

	sum := sha256.Sum256([]byte(bearerToken))
	tokHash := hex.EncodeToString(sum[:])
	if _, err := db.SQL().ExecContext(ctx, `
INSERT INTO oauth_tokens (token_hash, resource, scope, expires_at, principal_id)
VALUES (?, ?, 'mcp', ?, ?)`,
		tokHash, authserver.ResourceURL(publicURL), exp, principalID,
	); err != nil {
		t.Fatalf("insert oauth_token: %v", err)
	}

	kp := secrets.StaticKEK("", bytes.Repeat([]byte{0x11}, secrets.KEKSize))
	env := secrets.NewEnvelope(kp)
	clk := clock.Real{}
	secReg := obs.NewSecretRegistry()
	tokStore := accounts.NewTokenStore(db, env, clk, secReg)
	acctReg := accounts.NewRegistry(db, tokStore, clk, nil)

	acct, err := acctReg.UpsertAccount(ctx, accounts.UpsertAccountParams{
		PrincipalID: principalID,
		Platform:    accounts.PlatformInstagram,
		MetaUserID:  igUserID,
		Handle:      handle,
		AuthProfile: string(domain.AuthUnified),
		Status:      accounts.StatusActive,
	})
	if err != nil {
		t.Fatalf("UpsertAccount: %v", err)
	}
	if err := tokStore.Put(ctx, accounts.Token{
		AccountID:   acct.ID,
		Kind:        accounts.TokenKindLongLived,
		Value:       igToken,
		RefreshedAt: now,
		Scopes: []string{
			"instagram_basic",
			"instagram_content_publish",
			"instagram_manage_comments",
			"instagram_manage_insights",
			"instagram_manage_messages",
		},
		Source: accounts.TokenSourceImported,
	}); err != nil {
		t.Fatalf("tokStore.Put: %v", err)
	}
}

func startIGDMRemoteBinary(t *testing.T, bin, dbPath, metaBaseURL, webhookSecret string, extraArgs ...string) (string, *lockedBuffer, func()) {
	t.Helper()
	// Pick a free ephemeral port by starting on port 0, then we pass publicURL using 127.0.0.1.
	// Because --public-url must match oauth_tokens.resource, we bind a free port first, close it,
	// and pass it to the binary.
	tmpSrv := metafake.New(t)
	_ = tmpSrv
	baseEnv := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + filepath.Dir(dbPath),
		"THREADS_INSTAGRAM_MCP_KEK=" + testKEKBase64,
		"THREADS_INSTAGRAM_MCP_META_BASE_URL=" + metaBaseURL,
		"THREADS_INSTAGRAM_MCP_JOB_POLL_INTERVAL=50ms",
	}
	args := []string{
		"serve",
		"--mode=remote",
		"--bind=127.0.0.1",
		"--port=0",
		"--allow-insecure-public-url",
		"--public-url=http://127.0.0.1:18080",
		"--db-path=" + dbPath,
		"--meta-app-secret=" + webhookSecret,
	}
	args = append(args, extraArgs...)

	cmd := exec.Command(bin, args...)
	cmd.Env = baseEnv
	stderrBuf := &lockedBuffer{}
	cmd.Stderr = stderrBuf
	exited := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start remote binary: %v", err)
	}
	go func() { exited <- cmd.Wait() }()

	stop := func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-exited:
		case <-time.After(shutdownDeadline):
			_ = cmd.Process.Kill()
			<-exited
		}
	}
	t.Cleanup(stop)

	addr := waitForListeningAddr(t, stderrBuf, exited)
	return "http://" + addr, stderrBuf, stop
}

// T-20-02-5
// FR-123 AC1
func TestE2E_Remote_IGDMOffByDefault(t *testing.T) {
	testkit.NoNetwork(t)
	bin := testkit.BuildBinary(t)
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "remote_dm_off.db")

	const (
		webhookSecret = "e2e_ig_dm_secret"
		bearerToken   = "e2e_remote_bearer_dm_off_token_001"
		publicURL     = "http://127.0.0.1:18080"
	)

	loopbackTransport := &http.Transport{}
	t.Cleanup(loopbackTransport.CloseIdleConnections)

	mf := metafake.New(t, metafake.WithAppSecret(webhookSecret), metafake.WithMediaClient(&http.Client{Transport: loopbackTransport}))
	mf.Seed("ig-dm-user-wrote-1h-ago")
	mfSrv := mf.Server()

	seedRemoteOAuthTokenAndIGAccount(t, dbPath, publicURL, "user_dm_off", bearerToken, metafake.IGBusinessAccountID, metafake.IGUnifiedUsername, metafake.IGUnifiedToken)

	listenURL, stderrBuf, _ := startIGDMRemoteBinary(t, bin, dbPath, mfSrv.URL, webhookSecret, "--toolsets=ops,ig.read,ig.write,ig.dm")

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	client := mcp.NewClient(&mcp.Implementation{Name: "e2e-dm-off", Version: "v0.0.0"}, nil)
	tr := &mcp.StreamableClientTransport{
		Endpoint:             listenURL + "/mcp",
		HTTPClient:           &http.Client{Transport: &bearerRT{next: loopbackTransport, token: bearerToken}},
		DisableStandaloneSSE: true,
	}
	cs, err := client.Connect(ctx, tr, &mcp.ClientSessionOptions{ProtocolVersion: mcpserver.EraModern})
	if err != nil {
		t.Fatalf("connect remote MCP: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	// 1. tools/list must NOT include any ig_dm_* tools.
	listRes, err := cs.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	names := make([]string, 0, len(listRes.Tools))
	for _, tool := range listRes.Tools {
		names = append(names, tool.Name)
	}
	for _, hidden := range []string{"ig_dm_list_threads", "ig_dm_get_thread", "ig_dm_send"} {
		if slices.Contains(names, hidden) {
			t.Errorf("remote tools/list unexpectedly includes %q without --enable-ig-dm", hidden)
		}
	}

	// 2. stderr must contain the warning.
	if !strings.Contains(stderrBuf.String(), "ig.dm requires --enable-ig-dm") {
		t.Errorf("remote stderr missing warning 'ig.dm requires --enable-ig-dm':\n%s", stderrBuf.String())
	}

	// 3. Calling ig_dm_send returns tool_disabled with hint naming --enable-ig-dm and zero Meta DM calls.
	callRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "ig_dm_send",
		Arguments: map[string]any{
			"recipient_id": metafake.IGDMUserID,
			"text":         "Hello!",
		},
	})
	if err != nil {
		t.Fatalf("CallTool(ig_dm_send): %v", err)
	}
	if !callRes.IsError {
		t.Fatalf("ig_dm_send succeeded unexpectedly")
	}
	errMap := decodeStructuredMap(t, callRes)
	errObj, _ := errMap["error"].(map[string]any)
	if errObj["kind"] != "tool_disabled" {
		t.Errorf("error.kind = %v, want tool_disabled", errObj["kind"])
	}
	if hint, _ := errObj["hint"].(string); !strings.Contains(hint, "--enable-ig-dm") {
		t.Errorf("error.hint = %q, want to mention --enable-ig-dm", hint)
	}
	for _, call := range mf.Inspect().Calls() {
		if strings.HasPrefix(call.Endpoint, "ig_dm_") {
			t.Errorf("metafake saw unexpected DM call %+v", call)
		}
	}
}

// T-20-04-5
// FR-123 AC3
func TestE2E_Remote_IGDMInboundToInboxAndNotify(t *testing.T) {
	testkit.NoNetwork(t)
	bin := testkit.BuildBinary(t)
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "remote_dm_inbound.db")

	const (
		webhookSecret = "e2e_ig_dm_inbound_secret"
		bearerToken   = "e2e_remote_bearer_dm_on_token_001"
		publicURL     = "http://127.0.0.1:18080"
	)

	loopbackTransport := &http.Transport{}
	t.Cleanup(loopbackTransport.CloseIdleConnections)

	mf := metafake.New(t, metafake.WithAppSecret(webhookSecret), metafake.WithMediaClient(&http.Client{Transport: loopbackTransport}))
	mf.Seed("ig-dm-user-wrote-1h-ago")
	mfSrv := mf.Server()

	seedRemoteOAuthTokenAndIGAccount(t, dbPath, publicURL, "user_dm_on", bearerToken, metafake.IGBusinessAccountID, metafake.IGUnifiedUsername, metafake.IGUnifiedToken)

	listenURL, _, _ := startIGDMRemoteBinary(t, bin, dbPath, mfSrv.URL, webhookSecret, "--enable-ig-dm", "--toolsets=ops,threads.read,ig.read")

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var (
		mu       sync.Mutex
		notified []string
		notifyCh = make(chan string, 4)
	)
	client := mcp.NewClient(&mcp.Implementation{Name: "e2e-dm-inbound", Version: "v0.0.0"}, &mcp.ClientOptions{
		ResourceUpdatedHandler: func(_ context.Context, req *mcp.ResourceUpdatedNotificationRequest) {
			if req != nil && req.Params != nil {
				mu.Lock()
				notified = append(notified, req.Params.URI)
				mu.Unlock()
				select {
				case notifyCh <- req.Params.URI:
				default:
				}
			}
		},
	})
	// Use stateful SSE so server->client resources/updated notifications are delivered!
	tr := &mcp.StreamableClientTransport{
		Endpoint:   listenURL + "/mcp",
		HTTPClient: &http.Client{Transport: &bearerRT{next: loopbackTransport, token: bearerToken}},
	}
	cs, err := client.Connect(ctx, tr, &mcp.ClientSessionOptions{ProtocolVersion: mcpserver.EraLegacy})
	if err != nil {
		t.Fatalf("connect remote MCP: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	if err := cs.Subscribe(ctx, &mcp.SubscribeParams{URI: inbox.ResourceURI}); err != nil {
		t.Fatalf("Subscribe(%s): %v", inbox.ResourceURI, err)
	}

	// Emit signed IG DM webhook from metafake to the binary's /webhooks/instagram.
	if err := mf.EmitIGMessage(listenURL+"/webhooks/instagram", metafake.IGMessageEvent{
		From: metafake.IGDMUserID,
		To:   metafake.IGBusinessAccountID,
		Text: "Hi, do you ship to Berlin?",
		MID:  "mid_e2e_berlin_001",
		At:   time.Now().UTC(),
	}); err != nil {
		t.Fatalf("EmitIGMessage: %v", err)
	}

	// Also emit an unknown account DM webhook: must return 200 and create no inbox row.
	if err := mf.EmitIGMessage(listenURL+"/webhooks/instagram", metafake.IGMessageEvent{
		From: "igsid_stranger",
		To:   "igb_unknown_acct",
		Text: "Should be ignored",
		MID:  "mid_e2e_unknown_001",
		At:   time.Now().UTC(),
	}); err != nil {
		t.Fatalf("EmitIGMessage(unknown): %v", err)
	}

	// Wait for resources/updated notification for threads-instagram-mcp://inbox.
	select {
	case uri := <-notifyCh:
		if uri != inbox.ResourceURI {
			t.Errorf("notified URI = %q, want %q", uri, inbox.ResourceURI)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for resources/updated on %s", inbox.ResourceURI)
	}

	// Verify inbox_list returns the DM item with snippet marked untrusted.
	inboxRes := callToolStructured(t, cs, "inbox_list", map[string]any{"kind": "dm"})
	items, _ := inboxRes["items"].([]any)
	if len(items) != 1 {
		b, _ := json.MarshalIndent(inboxRes, "", "  ")
		t.Fatalf("inbox_list(kind=dm) len = %d, want 1:\n%s", len(items), string(b))
	}
	it, _ := items[0].(map[string]any)
	if it["kind"] != "dm" || it["ref_id"] != "mid_e2e_berlin_001" {
		t.Errorf("inbox item = %+v, want kind=dm ref_id=mid_e2e_berlin_001", it)
	}
	untrusted, _ := it["untrusted"].(map[string]any)
	if untrusted["untrusted"] != true || untrusted["text"] != "Hi, do you ship to Berlin?" {
		t.Errorf("inbox item.untrusted = %+v, want untrusted=true text='Hi, do you ship to Berlin?'", untrusted)
	}
}
