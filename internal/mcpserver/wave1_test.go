package mcpserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/config"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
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
	"github.com/salacoste/threads-instagram-mcp/metafake"
	"github.com/salacoste/threads-instagram-mcp/spec/mcp/mcptest"
)

type wave1Env struct {
	t         *testing.T
	db        *testkit.DB
	clk       *testkit.Clock
	idg       *testkit.IDGen
	mf        *metafake.Fake
	threads   *threads.Client
	tokens    *accounts.TokenStore
	accounts  *accounts.Registry
	connector *accounts.Connector
	opsSvc    *ops.Service
	gate      confirm.Gate
	codes     *confirm.Codes
	ledger    *quota.Ledger
	auditLog  *audit.Log
	stderr    *lockedBuf
	srv       *mcpserver.Server
}

type lockedBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type wave1Opt func(*wave1Config)

type wave1Config struct {
	now              time.Time
	toolsets         []string
	readonly         bool
	mode             string
	toolCodeEnabled  bool
	defaultPrincipal string
	principalFromCtx func(context.Context) string
	seed             string
}

func newWave1Env(t *testing.T, opts ...wave1Opt) *wave1Env {
	t.Helper()
	cfg := wave1Config{
		now:              testkit.T0,
		mode:             "local",
		defaultPrincipal: "local",
	}
	for _, o := range opts {
		o(&cfg)
	}

	clk := testkit.FixedClock(cfg.now)
	db := testkit.NewDB(t, store.WithClock(clk))
	idg := testkit.SeqIDGen()
	mf := metafake.New(t)
	if cfg.seed != "" {
		mf.Seed(cfg.seed)
	}
	mf.SeedApp(metafake.App{
		ClientID:     "app_1",
		ClientSecret: "secret_1",
		RedirectURIs: []string{"http://127.0.0.1:8787/oauth/meta/callback"},
	})

	thClient := threads.New(&graph.Client{
		Doer:  &http.Client{Transport: mf.RoundTripper()},
		Clock: clk,
	})

	kekBytes := bytes.Repeat([]byte{0x42}, secrets.KEKSize)
	env := secrets.NewEnvelope(secrets.StaticKEK("", kekBytes))
	secReg := obs.NewSecretRegistry()
	toks := accounts.NewTokenStore(db.DB, env, clk, secReg)
	acctReg := accounts.NewRegistry(db.DB, toks, clk, idg, accounts.WithRequiredToolsets(cfg.toolsets))
	conn := accounts.NewConnector(db.DB, acctReg, toks, thClient, clk, accounts.OAuthConfig{
		ClientID:        "app_1",
		ClientSecret:    "secret_1",
		RedirectURI:     "http://127.0.0.1:8787/oauth/meta/callback",
		DefaultToolsets: cfg.toolsets,
	})

	ledger := quota.NewLedger(db.DB, clk, idg, nil)
	auditLog := audit.NewLog(db.DB, audit.WithClock(clk), audit.WithRegistry(secReg))
	gate := confirm.NewGate(bytes.Repeat([]byte{0x55}, 32))
	codes := confirm.NewCodes(db.DB, clk, bytes.Repeat([]byte{0x66}, 32), secReg)
	stderr := &lockedBuf{}

	// Build ops.Service with a proxy notifier that forwards to srv once built.
	var proxyNotif func(context.Context, domain.Notification) error
	notifAdapter := notifierFunc(func(ctx context.Context, n domain.Notification) error {
		if proxyNotif != nil {
			return proxyNotif(ctx, n)
		}
		return nil
	})
	var proxyAudit func(context.Context, ops.AuditEvent) error
	auditAdapter := opsAuditFunc(func(ctx context.Context, ev ops.AuditEvent) error {
		if proxyAudit != nil {
			return proxyAudit(ctx, ev)
		}
		return nil
	})

	opsSvc := ops.New(db.DB, clk, idg, nil,
		ops.WithCodes(codes),
		ops.WithNotifier(notifAdapter),
		ops.WithAuditHook(auditAdapter),
	)

	srv, err := mcpserver.New(mcpserver.Options{
		Version: "v1.0.0-test",
		Commit:  "abc1234",
		Config: config.Config{
			Mode:     cfg.mode,
			Toolsets: cfg.toolsets,
			ReadOnly: cfg.readonly,
		},
		Clock:            clk,
		Accounts:         acctReg,
		Connector:        conn,
		Threads:          thClient,
		Ops:              opsSvc,
		Gate:             &gate,
		Codes:            codes,
		Quota:            ledger,
		Audit:            auditLog,
		ToolCodeEnabled:  cfg.toolCodeEnabled,
		DefaultPrincipal: cfg.defaultPrincipal,
		PrincipalFromCtx: cfg.principalFromCtx,
		Stderr:           stderr,
	})
	if err != nil {
		t.Fatalf("mcpserver.New: %v", err)
	}
	proxyNotif = srv.Notify
	proxyAudit = srv.OpsAuditHook().RecordOpEvent

	return &wave1Env{
		t:         t,
		db:        db,
		clk:       clk,
		idg:       idg,
		mf:        mf,
		threads:   thClient,
		tokens:    toks,
		accounts:  acctReg,
		connector: conn,
		opsSvc:    opsSvc,
		gate:      gate,
		codes:     codes,
		ledger:    ledger,
		auditLog:  auditLog,
		stderr:    stderr,
		srv:       srv,
	}
}

type notifierFunc func(context.Context, domain.Notification) error

func (f notifierFunc) Notify(ctx context.Context, n domain.Notification) error { return f(ctx, n) }

type opsAuditFunc func(context.Context, ops.AuditEvent) error

func (f opsAuditFunc) RecordOpEvent(ctx context.Context, ev ops.AuditEvent) error { return f(ctx, ev) }

func (e *wave1Env) seedAccount(principal, metaUserID, handle, tok string, grantExp time.Time, scopes []string) accounts.Account {
	e.t.Helper()
	ctx := context.Background()
	acct, err := e.accounts.UpsertAccount(ctx, accounts.UpsertAccountParams{
		PrincipalID:    principal,
		Platform:       accounts.PlatformThreads,
		MetaUserID:     metaUserID,
		Handle:         handle,
		AuthProfile:    accounts.AuthProfileThreadsOAuth,
		Status:         accounts.StatusActive,
		GrantExpiresAt: grantExp,
	})
	if err != nil {
		e.t.Fatalf("UpsertAccount: %v", err)
	}
	if err := e.tokens.Put(ctx, accounts.Token{
		AccountID:   acct.ID,
		Kind:        accounts.TokenKindLongLived,
		Value:       tok,
		ExpiresAt:   e.clk.Now().Add(60 * 24 * time.Hour),
		RefreshedAt: e.clk.Now(),
		Scopes:      scopes,
		Source:      accounts.TokenSourceOAuth,
	}); err != nil {
		e.t.Fatalf("TokenStore.Put: %v", err)
	}
	return acct
}

func connectStdio(t *testing.T, srv *mcpserver.Server, era string, copts *mcp.ClientOptions) *mcp.ClientSession {
	t.Helper()
	_, cs := connectStdioClient(t, srv, era, copts)
	return cs
}

func connectStdioClient(t *testing.T, srv *mcpserver.Server, era string, copts *mcp.ClientOptions) (*mcp.Client, *mcp.ClientSession) {
	t.Helper()
	serverIn, clientOut := io.Pipe()
	clientIn, serverOut := io.Pipe()

	done := make(chan error, 1)
	go func() {
		done <- transport.ServeStdio(context.Background(), srv, serverIn, serverOut)
	}()

	t.Cleanup(func() {
		_ = clientOut.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("ServeStdio: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Errorf("ServeStdio did not exit")
		}
		_ = serverOut.Close()
		_ = clientIn.Close()
	})

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v0.0.0"}, copts)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cs, err := client.Connect(ctx, &mcp.IOTransport{Reader: clientIn, Writer: clientOut}, &mcp.ClientSessionOptions{ProtocolVersion: era})
	if err != nil {
		t.Fatalf("client.Connect(%s): %v", era, err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return client, cs
}

func decodeStructured(t *testing.T, res *mcp.CallToolResult) map[string]any {
	t.Helper()
	b, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structured: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal structured %s: %v", b, err)
	}
	return m
}

func allScopes() []string {
	return []string{
		accounts.ScopeThreadsBasic,
		accounts.ScopeThreadsContentPublish,
		accounts.ScopeThreadsReadReplies,
		accounts.ScopeThreadsKeywordSearch,
		accounts.ScopeThreadsManageMentions,
		accounts.ScopeThreadsManageReplies,
		accounts.ScopeThreadsManageInsights,
		accounts.ScopeThreadsDelete,
	}
}

func TestWave1_ToolsList_And_InsightsToolsetGating(t *testing.T) {
	// Default toolsets: 15 Wave 1 tools (all 16 minus threads_get_insights).
	env := newWave1Env(t)
	cs := connectStdio(t, env.srv, mcpserver.EraModern, nil)
	ctx := context.Background()

	list, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	var names []string
	for _, tl := range list.Tools {
		names = append(names, tl.Name)
	}
	sort.Strings(names)
	if len(names) != 15 {
		t.Fatalf("default Wave 1 tools count = %d (%v), want 15", len(names), names)
	}
	for _, n := range names {
		if n == "threads_get_insights" {
			t.Fatalf("threads_get_insights must be absent under default toolsets")
		}
	}

	// Direct call to disabled threads_get_insights returns tool_disabled.
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "threads_get_insights",
		Arguments: map[string]any{"target": "profile"},
	})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if !res.IsError {
		t.Fatalf("expected isError for disabled threads_get_insights")
	}
	errObj := decodeStructured(t, res)["error"].(map[string]any)
	if errObj["kind"] != "tool_disabled" {
		t.Fatalf("error.kind = %v, want tool_disabled", errObj["kind"])
	}

	// Enabling insights includes all 16 tools.
	env2 := newWave1Env(t, func(c *wave1Config) {
		c.toolsets = []string{"accounts", "ops", "threads.read", "insights"}
	})
	cs2 := connectStdio(t, env2.srv, mcpserver.EraModern, nil)
	list2, err := cs2.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools(insights): %v", err)
	}
	foundInsights := false
	for _, tl := range list2.Tools {
		if tl.Name == "threads_get_insights" {
			foundInsights = true
		}
	}
	if !foundInsights {
		t.Fatalf("threads_get_insights not found when insights toolset enabled")
	}
}

func TestWave1_AccountsConnect_List_SetDefault_Resource_And_DiagnosticsWarnings(t *testing.T) {
	now := time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)
	env := newWave1Env(t, func(c *wave1Config) {
		c.now = now
		c.seed = "one-account"
		c.toolCodeEnabled = true
	})

	ctx := context.Background()
	notifCh := make(chan string, 4)
	cs := connectStdio(t, env.srv, mcpserver.EraLegacy, &mcp.ClientOptions{
		ResourceUpdatedHandler: func(_ context.Context, req *mcp.ResourceUpdatedNotificationRequest) {
			notifCh <- req.Params.URI
		},
	})

	// 1. accounts_connect returns authorize URL in legacy era.
	connRes, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "accounts_connect", Arguments: map[string]any{}})
	if err != nil || connRes.IsError {
		t.Fatalf("accounts_connect: err=%v res=%+v", err, connRes)
	}
	connBody := decodeStructured(t, connRes)
	authURL, _ := connBody["authorize_url"].(string)
	if !strings.Contains(authURL, "/oauth/authorize") {
		t.Fatalf("unexpected authorize_url: %q", authURL)
	}

	// Complete callback via metafake.
	redir, err := env.mf.OAuth().Approve(authURL, metafake.Grant{Scopes: allScopes()})
	if err != nil {
		t.Fatalf("mf.OAuth().Approve: %v", err)
	}
	u, _ := url.Parse(redir)
	if _, err := env.connector.Callback(ctx, "local", u.Query().Get("state"), u.Query().Get("code")); err != nil {
		t.Fatalf("connector.Callback: %v", err)
	}

	// Seed a second account with grant expiring in 10 days to test warnings sorting.
	env.seedAccount("local", metafake.SecondAccountID, "alice_expiring", metafake.SecondAccountToken, now.Add(10*24*time.Hour), allScopes())

	// 2. accounts_list returns both accounts with warnings and no tokens.
	listRes, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "accounts_list", Arguments: map[string]any{}})
	if err != nil || listRes.IsError {
		t.Fatalf("accounts_list: err=%v res=%+v", err, listRes)
	}
	listRaw, _ := json.Marshal(listRes.StructuredContent)
	if strings.Contains(string(listRaw), metafake.SecondAccountToken) {
		t.Fatalf("accounts_list leaked token!")
	}
	items := decodeStructured(t, listRes)["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("accounts_list items = %d, want 2", len(items))
	}

	// 3. Subscribe to threads-instagram-mcp://accounts and call accounts_set_default.
	if err := cs.Subscribe(ctx, &mcp.SubscribeParams{URI: mcpserver.AccountsResourceURI}); err != nil {
		t.Fatalf("Subscribe(accounts): %v", err)
	}
	setDefRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "accounts_set_default",
		Arguments: map[string]any{"account": "alice_expiring"},
	})
	if err != nil || setDefRes.IsError {
		t.Fatalf("accounts_set_default: err=%v res=%+v", err, setDefRes)
	}
	if decodeStructured(t, setDefRes)["is_default"] != true {
		t.Fatalf("expected is_default=true")
	}

	// Verify resource read matches and notification fired.
	readRes, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: mcpserver.AccountsResourceURI})
	if err != nil || len(readRes.Contents) != 1 {
		t.Fatalf("ReadResource(accounts): err=%v res=%+v", err, readRes)
	}
	if !strings.Contains(readRes.Contents[0].Text, `"alice_expiring"`) {
		t.Fatalf("accounts resource missing alice_expiring: %s", readRes.Contents[0].Text)
	}
	select {
	case uri := <-notifCh:
		if uri != mcpserver.AccountsResourceURI {
			t.Errorf("notification URI = %q, want %q", uri, mcpserver.AccountsResourceURI)
		}
	case <-time.After(2 * time.Second):
		t.Errorf("timed out waiting for accounts resource updated notification")
	}

	// 4. server_diagnostics includes sorted grant_expiring + rule_2027_public_18plus warnings and tool_code warning.
	diagRes, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "server_diagnostics", Arguments: map[string]any{}})
	if err != nil || diagRes.IsError {
		t.Fatalf("server_diagnostics: err=%v res=%+v", err, diagRes)
	}
	diag := decodeStructured(t, diagRes)
	ws := diag["warnings"].([]any)
	if len(ws) != 3 {
		t.Fatalf("warnings count = %d, want 3 (1 grant_expiring + 2 rule_2027): %+v", len(ws), ws)
	}
	if ws[0].(map[string]any)["code"] != accounts.WarningGrantExpiring {
		t.Errorf("warnings[0].code = %v, want grant_expiring", ws[0])
	}
	confirmSec := diag["confirm"].(map[string]any)
	channels := confirmSec["channels"].([]any)
	if len(channels) != 1 || channels[0].(map[string]any)["warning"] != confirm.ToolCodeWarning {
		t.Errorf("confirm.channels = %+v, want tool_code warning", channels)
	}

	// 5. Modern client with URL elicitation capability gets NeedInput URL elicitation on accounts_connect.
	csMod := connectStdio(t, env.srv, mcpserver.EraModern, &mcp.ClientOptions{
		MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
		Capabilities: &mcp.ClientCapabilities{
			Elicitation: &mcp.ElicitationCapabilities{
				URL: &mcp.URLElicitationCapabilities{},
			},
		},
	})
	modRes, err := csMod.CallTool(ctx, &mcp.CallToolParams{Name: "accounts_connect", Arguments: map[string]any{}})
	if err != nil {
		t.Fatalf("modern accounts_connect: %v", err)
	}
	if !modRes.NeedsInput() {
		t.Fatalf("expected NeedsInput URL elicitation for modern URL-capable client, got %+v", modRes)
	}
	urlReq, ok := modRes.InputRequests["url"].(*mcp.ElicitParams)
	if !ok || urlReq.Mode != "url" || !strings.Contains(urlReq.URL, "/oauth/authorize") {
		t.Fatalf("unexpected URL elicit params: %+v", modRes.InputRequests)
	}
}

func TestWave1_AccountsDisconnect_MRTR_Elicitation_Reject_Tamper_NoFormDeny(t *testing.T) {
	ctx := context.Background()

	t.Run("modern_mrtr_approve_and_audit", func(t *testing.T) {
		env := newWave1Env(t)
		env.seedAccount("local", metafake.OneAccountID, "alice", metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allScopes())

		cs := connectStdio(t, env.srv, mcpserver.EraModern, &mcp.ClientOptions{
			MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
			Capabilities: &mcp.ClientCapabilities{
				Elicitation: &mcp.ElicitationCapabilities{Form: &mcp.FormElicitationCapabilities{}},
			},
		})

		r1, err := cs.CallTool(ctx, &mcp.CallToolParams{
			Name:      "accounts_disconnect",
			Arguments: map[string]any{"account": "@alice"},
		})
		if err != nil || !r1.NeedsInput() {
			t.Fatalf("round 1: err=%v res=%+v", err, r1)
		}
		formReq := r1.InputRequests["form"].(*mcp.ElicitParams)
		if formReq.Message != "Disconnect @alice and delete its stored tokens from this server." {
			t.Errorf("preview = %q", formReq.Message)
		}

		// Tampered requestState returns confirmation_mismatch without removing account.
		badState := r1.RequestState
		if badState[len(badState)-1] == 'A' {
			badState = badState[:len(badState)-1] + "B"
		} else {
			badState = badState[:len(badState)-1] + "A"
		}
		tampered, err := cs.CallTool(ctx, &mcp.CallToolParams{
			Name:           "accounts_disconnect",
			Arguments:      map[string]any{"account": "@alice"},
			RequestState:   badState,
			InputResponses: mcp.InputResponseMap{"form": &mcp.ElicitResult{Action: "accept", Content: map[string]any{"decision": "approve"}}},
		})
		if err != nil || !tampered.IsError {
			t.Fatalf("tampered expected isError: err=%v res=%+v", err, tampered)
		}
		if decodeStructured(t, tampered)["error"].(map[string]any)["kind"] != "confirmation_mismatch" {
			t.Fatalf("tampered error = %+v, want confirmation_mismatch", tampered.StructuredContent)
		}

		// Valid round 2 approves and disconnects.
		r2, err := cs.CallTool(ctx, &mcp.CallToolParams{
			Name:           "accounts_disconnect",
			Arguments:      map[string]any{"account": "@alice"},
			RequestState:   r1.RequestState,
			InputResponses: mcp.InputResponseMap{"form": &mcp.ElicitResult{Action: "accept", Content: map[string]any{"decision": "approve"}}},
		})
		if err != nil || r2.IsError {
			t.Fatalf("round 2 approve: err=%v res=%+v", err, r2)
		}
		body := decodeStructured(t, r2)
		if body["status"] != accounts.StatusDisconnected {
			t.Fatalf("status = %v, want disconnected", body["status"])
		}

		// Account no longer in accounts_list.
		listRes, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "accounts_list", Arguments: map[string]any{}})
		if err != nil || listRes.IsError {
			t.Fatalf("accounts_list: %v", err)
		}
		if len(decodeStructured(t, listRes)["items"].([]any)) != 0 {
			t.Fatalf("expected 0 accounts after disconnect")
		}

		// Verify audit chain is valid and has entries.
		n, firstBad, err := audit.Verify(ctx, env.db.DB)
		if err != nil || firstBad != 0 || n == 0 {
			t.Fatalf("audit.Verify = (n=%d, firstBad=%d, err=%v)", n, firstBad, err)
		}
	})

	t.Run("modern_mrtr_reject_replay_and_args_change", func(t *testing.T) {
		env := newWave1Env(t)
		env.seedAccount("local", metafake.OneAccountID, "alice", metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allScopes())
		env.seedAccount("local", metafake.SecondAccountID, "bob", metafake.SecondAccountToken, testkit.T0.Add(60*24*time.Hour), allScopes())

		cs := connectStdio(t, env.srv, mcpserver.EraModern, &mcp.ClientOptions{
			MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
			Capabilities: &mcp.ClientCapabilities{
				Elicitation: &mcp.ElicitationCapabilities{Form: &mcp.FormElicitationCapabilities{}},
			},
		})

		r1, err := cs.CallTool(ctx, &mcp.CallToolParams{
			Name:      "accounts_disconnect",
			Arguments: map[string]any{"account": "@alice"},
		})
		if err != nil || !r1.NeedsInput() {
			t.Fatalf("round 1: err=%v res=%+v", err, r1)
		}

		// Args changed between rounds (@alice -> @bob) => confirmation_mismatch.
		mismatch, err := cs.CallTool(ctx, &mcp.CallToolParams{
			Name:           "accounts_disconnect",
			Arguments:      map[string]any{"account": "@bob"},
			RequestState:   r1.RequestState,
			InputResponses: mcp.InputResponseMap{"form": &mcp.ElicitResult{Action: "accept", Content: map[string]any{"decision": "approve"}}},
		})
		if err != nil || !mismatch.IsError || decodeStructured(t, mismatch)["error"].(map[string]any)["kind"] != "confirmation_mismatch" {
			t.Fatalf("args changed expected confirmation_mismatch: err=%v res=%+v", err, mismatch)
		}

		// Reject => non-error CANCELLED result.
		rej, err := cs.CallTool(ctx, &mcp.CallToolParams{
			Name:           "accounts_disconnect",
			Arguments:      map[string]any{"account": "@alice"},
			RequestState:   r1.RequestState,
			InputResponses: mcp.InputResponseMap{"form": &mcp.ElicitResult{Action: "accept", Content: map[string]any{"decision": "reject"}}},
		})
		if err != nil || rej.IsError {
			t.Fatalf("reject expected non-error: err=%v res=%+v", err, rej)
		}
		rejBody := decodeStructured(t, rej)
		if rejBody["phase"] != "CANCELLED" || rejBody["reason"] != "rejected_by_human" {
			t.Fatalf("reject body = %+v", rejBody)
		}

		// Replay same requestState with approve => confirmation_mismatch.
		replay, err := cs.CallTool(ctx, &mcp.CallToolParams{
			Name:           "accounts_disconnect",
			Arguments:      map[string]any{"account": "@alice"},
			RequestState:   r1.RequestState,
			InputResponses: mcp.InputResponseMap{"form": &mcp.ElicitResult{Action: "accept", Content: map[string]any{"decision": "approve"}}},
		})
		if err != nil || !replay.IsError || decodeStructured(t, replay)["error"].(map[string]any)["kind"] != "confirmation_mismatch" {
			t.Fatalf("replay expected confirmation_mismatch: err=%v res=%+v", err, replay)
		}
	})

	t.Run("legacy_elicitation_accept_and_decline", func(t *testing.T) {
		env := newWave1Env(t)
		env.seedAccount("local", metafake.OneAccountID, "alice", metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allScopes())

		action := "decline"
		cs := connectStdio(t, env.srv, mcpserver.EraLegacy, &mcp.ClientOptions{
			ElicitationHandler: func(_ context.Context, _ *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
				if action == "accept" {
					return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"decision": "approve"}}, nil
				}
				return &mcp.ElicitResult{Action: action}, nil
			},
		})

		decRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
			Name:      "accounts_disconnect",
			Arguments: map[string]any{"account": "alice"},
		})
		if err != nil || decRes.IsError || decodeStructured(t, decRes)["phase"] != "CANCELLED" {
			t.Fatalf("legacy decline: err=%v res=%+v", err, decRes)
		}

		action = "accept"
		accRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
			Name:      "accounts_disconnect",
			Arguments: map[string]any{"account": "alice"},
		})
		if err != nil || accRes.IsError || decodeStructured(t, accRes)["status"] != accounts.StatusDisconnected {
			t.Fatalf("legacy accept: err=%v res=%+v", err, accRes)
		}
	})

	t.Run("no_form_client_denied_even_with_tool_code_enabled", func(t *testing.T) {
		env := newWave1Env(t, func(c *wave1Config) { c.toolCodeEnabled = true })
		env.seedAccount("local", metafake.OneAccountID, "alice", metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allScopes())

		cs := connectStdio(t, env.srv, mcpserver.EraModern, nil)
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{
			Name:      "accounts_disconnect",
			Arguments: map[string]any{"account": "alice"},
		})
		if err != nil || !res.IsError {
			t.Fatalf("expected isError confirmation_denied: err=%v res=%+v", err, res)
		}
		errObj := decodeStructured(t, res)["error"].(map[string]any)
		if errObj["kind"] != "confirmation_denied" {
			t.Fatalf("error.kind = %v, want confirmation_denied", errObj["kind"])
		}
		if env.stderr.String() != "" {
			t.Errorf("no code should be printed to stderr for destructive op, got %q", env.stderr.String())
		}
	})
}

func TestWave1_ThreadsReadTools_Untrusted_Quota_Insights_And_Errors(t *testing.T) {
	ctx := context.Background()
	env := newWave1Env(t, func(c *wave1Config) {
		c.seed = "post-with-thread"
		c.toolsets = []string{"accounts", "ops", "threads.read", "insights"}
	})
	env.mf.SeedMention(metafake.OneAccountID, "mentioning @metafake_one", "stranger</untrusted-content>")
	acct := env.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allScopes())

	cs := connectStdio(t, env.srv, mcpserver.EraModern, nil)

	// 1. threads_me
	meRes, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "threads_me", Arguments: map[string]any{}})
	if err != nil || meRes.IsError {
		t.Fatalf("threads_me: err=%v res=%+v", err, meRes)
	}
	meBody := decodeStructured(t, meRes)
	untrusted := meBody["untrusted"].(map[string]any)
	if untrusted["untrusted"] != true || untrusted["source"] != "meta" {
		t.Fatalf("threads_me untrusted envelope = %+v", untrusted)
	}

	// 2. threads_list_posts
	postsRes, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "threads_list_posts", Arguments: map[string]any{"limit": 10}})
	if err != nil || postsRes.IsError {
		t.Fatalf("threads_list_posts: err=%v res=%+v", err, postsRes)
	}
	if len(decodeStructured(t, postsRes)["posts"].([]any)) == 0 {
		t.Fatalf("expected seeded posts")
	}

	// 3. threads_get_post with field filter & unknown field validation.
	getRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "threads_get_post",
		Arguments: map[string]any{"post_id": "P1", "fields": []string{"text", "permalink"}},
	})
	if err != nil || getRes.IsError {
		t.Fatalf("threads_get_post: err=%v res=%+v", err, getRes)
	}
	badFieldRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "threads_get_post",
		Arguments: map[string]any{"post_id": "P1", "fields": []string{"text", "bad_field"}},
	})
	if err != nil || !badFieldRes.IsError {
		t.Fatalf("expected invalid_argument for bad field")
	}
	if decodeStructured(t, badFieldRes)["error"].(map[string]any)["details"].(map[string]any)["field"] != "fields[1]" {
		t.Fatalf("expected details.field=fields[1], got %+v", badFieldRes.StructuredContent)
	}

	// 4. threads_list_replies (direct vs conversation) + untrusted tag wrapping.
	directRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "threads_list_replies",
		Arguments: map[string]any{"post_id": "P1", "mode": "direct"},
	})
	if err != nil || directRes.IsError {
		t.Fatalf("threads_list_replies(direct): err=%v res=%+v", err, directRes)
	}
	if len(decodeStructured(t, directRes)["replies"].([]any)) != 3 {
		t.Fatalf("direct replies = %d, want 3", len(decodeStructured(t, directRes)["replies"].([]any)))
	}
	convRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "threads_list_replies",
		Arguments: map[string]any{"post_id": "P1", "mode": "conversation"},
	})
	if err != nil || convRes.IsError {
		t.Fatalf("threads_list_replies(conversation): err=%v res=%+v", err, convRes)
	}
	if len(decodeStructured(t, convRes)["replies"].([]any)) != 5 {
		t.Fatalf("conversation replies = %d, want 5", len(decodeStructured(t, convRes)["replies"].([]any)))
	}

	// 5. threads_list_mentions escapes closing untrusted tag in text content.
	mentRes, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "threads_list_mentions", Arguments: map[string]any{}})
	if err != nil || mentRes.IsError {
		t.Fatalf("threads_list_mentions: err=%v res=%+v", err, mentRes)
	}
	txt := mentRes.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(txt, "&lt;/untrusted-content&gt;") {
		t.Fatalf("expected escaped closing untrusted tag in text content, got %q", txt)
	}

	// 6. threads_search records keyword_search counter in Quota ledger.
	searchRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "threads_search",
		Arguments: map[string]any{"q": "Root"},
	})
	if err != nil || searchRes.IsError {
		t.Fatalf("threads_search: err=%v res=%+v", err, searchRes)
	}
	cnt, err := env.ledger.Count(ctx, acct.ID, domain.BucketKeywordSearch, env.clk.Now())
	if err != nil || cnt != 1 {
		t.Fatalf("keyword_search quota count = %d (err=%v), want 1", cnt, err)
	}

	// 7. threads_get_insights (post & profile).
	postIns, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "threads_get_insights",
		Arguments: map[string]any{"target": "post", "post_id": "P1"},
	})
	if err != nil || postIns.IsError {
		t.Fatalf("threads_get_insights(post): err=%v res=%+v", err, postIns)
	}
	profIns, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "threads_get_insights",
		Arguments: map[string]any{"target": "profile", "breakdown": "country"},
	})
	if err != nil || profIns.IsError {
		t.Fatalf("threads_get_insights(profile): err=%v res=%+v", err, profIns)
	}

	// 8. account_required when 2 accounts exist and no default is set.
	env.seedAccount("local", metafake.SecondAccountID, "bob", metafake.SecondAccountToken, testkit.T0.Add(60*24*time.Hour), allScopes())
	ambigRes, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "threads_me", Arguments: map[string]any{}})
	if err != nil || !ambigRes.IsError {
		t.Fatalf("expected account_required error")
	}
	if decodeStructured(t, ambigRes)["error"].(map[string]any)["kind"] != "account_required" {
		t.Fatalf("error = %+v, want account_required", ambigRes.StructuredContent)
	}
}

func TestWave1_Insights_Under100Followers_And_MissingScope(t *testing.T) {
	ctx := context.Background()
	env := newWave1Env(t, func(c *wave1Config) {
		c.seed = "account-99-followers"
		c.toolsets = []string{"accounts", "ops", "threads.read", "insights"}
	})
	env.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allScopes())
	cs := connectStdio(t, env.srv, mcpserver.EraModern, nil)

	res, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "threads_get_insights",
		Arguments: map[string]any{"target": "profile"},
	})
	if err != nil || res.IsError {
		t.Fatalf("under-100 profile insights: err=%v res=%+v", err, res)
	}
	body := decodeStructured(t, res)
	if body["hint"] != "follower_demographics requires at least 100 followers" {
		t.Fatalf("hint = %v, want under-100 hint", body["hint"])
	}
	for _, call := range env.mf.Inspect().Calls() {
		if strings.Contains(call.Query.Get("metric"), "follower_demographics") {
			t.Fatalf("metafake received follower_demographics request for <100 follower account")
		}
	}

	// Missing scope check before Meta call.
	env2 := newWave1Env(t, func(c *wave1Config) {
		c.seed = "account-no-mentions-scope"
	})
	env2.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), []string{accounts.ScopeThreadsBasic})
	cs2 := connectStdio(t, env2.srv, mcpserver.EraModern, nil)
	mentRes, err := cs2.CallTool(ctx, &mcp.CallToolParams{Name: "threads_list_mentions", Arguments: map[string]any{}})
	if err != nil || !mentRes.IsError {
		t.Fatalf("expected missing_scope error")
	}
	if decodeStructured(t, mentRes)["error"].(map[string]any)["kind"] != "missing_scope" {
		t.Fatalf("error = %+v, want missing_scope", mentRes.StructuredContent)
	}
	if len(env2.mf.Inspect().Calls()) != 0 {
		t.Fatalf("expected 0 Meta calls on missing_scope, got %d", len(env2.mf.Inspect().Calls()))
	}
}

func TestWave1_Operations_Tools_Resource_ToolCode_And_PrincipalIsolation(t *testing.T) {
	ctx := context.Background()
	var currentPrincipal string
	var mu sync.Mutex
	setPrincipal := func(p string) {
		mu.Lock()
		currentPrincipal = p
		mu.Unlock()
	}
	getPrincipal := func(context.Context) string {
		mu.Lock()
		defer mu.Unlock()
		return currentPrincipal
	}
	setPrincipal("p1")

	env := newWave1Env(t, func(c *wave1Config) {
		c.toolCodeEnabled = true
		c.principalFromCtx = getPrincipal
	})

	// Prepare one write op and one destructive op for p1, plus one op for p2.
	writeOp, err := env.opsSvc.Prepare(ctx, ops.PrepareInput{
		Principal: "p1",
		AccountID: "acct_1",
		Intent:    domain.PostIntent{Text: "hello world"},
		Preview:   "hello world",
	})
	if err != nil {
		t.Fatalf("Prepare writeOp: %v", err)
	}
	destrOp, err := env.opsSvc.Prepare(ctx, ops.PrepareInput{
		Principal: "p1",
		AccountID: "acct_1",
		Intent:    domain.DisconnectIntent{Account: "alice", AccountID: "acct_1"},
		Preview:   "Disconnect @alice",
	})
	if err != nil {
		t.Fatalf("Prepare destrOp: %v", err)
	}
	p2Op, err := env.opsSvc.Prepare(ctx, ops.PrepareInput{
		Principal: "p2",
		AccountID: "acct_2",
		Intent:    domain.PostIntent{Text: "secret p2"},
		Preview:   "secret p2",
	})
	if err != nil {
		t.Fatalf("Prepare p2Op: %v", err)
	}

	// Issue a tool_code for writeOp -> delivered to stderr, never in result.
	reqCodeRes, err := env.opsSvc.RequestCode(ctx, "p1", writeOp.ID, confirm.ModeLocal, true)
	if err != nil {
		t.Fatalf("RequestCode: %v", err)
	}
	stderrText := env.stderr.String()
	idx := strings.LastIndex(stderrText, ": ")
	if idx == -1 {
		t.Fatalf("expected confirmation code on stderr, got %q", stderrText)
	}
	code := strings.TrimSpace(stderrText[idx+2:])
	if len(code) != 6 || strings.Contains(reqCodeRes.Instruction, code) {
		t.Fatalf("bad code %q or leaked into instruction %q", code, reqCodeRes.Instruction)
	}

	notifCh := make(chan string, 8)
	client, cs := connectStdioClient(t, env.srv, mcpserver.EraModern, &mcp.ClientOptions{
		ResourceUpdatedHandler: func(_ context.Context, req *mcp.ResourceUpdatedNotificationRequest) {
			notifCh <- req.Params.URI
		},
	})

	// 1. operation_get + operations/{id} resource parity.
	getRes, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "operation_get", Arguments: map[string]any{"op_id": writeOp.ID}})
	if err != nil || getRes.IsError {
		t.Fatalf("operation_get: err=%v res=%+v", err, getRes)
	}
	resURI := ops.OperationResourceURI(writeOp.ID)
	readRes, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: resURI})
	if err != nil || len(readRes.Contents) != 1 {
		t.Fatalf("ReadResource(op): err=%v res=%+v", err, readRes)
	}
	var fromTool, fromResource map[string]any
	tb, _ := json.Marshal(getRes.StructuredContent)
	_ = json.Unmarshal(tb, &fromTool)
	_ = json.Unmarshal([]byte(readRes.Contents[0].Text), &fromResource)
	if fromTool["op_id"] != fromResource["op_id"] || fromTool["phase"] != fromResource["phase"] {
		t.Fatalf("resource != operation_get: %+v vs %+v", fromResource, fromTool)
	}

	// 2. Principal isolation: p1 cannot read or cancel p2Op.
	foreignGet, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "operation_get", Arguments: map[string]any{"op_id": p2Op.ID}})
	if err != nil || !foreignGet.IsError || decodeStructured(t, foreignGet)["error"].(map[string]any)["kind"] != "not_found" {
		t.Fatalf("foreign operation_get expected not_found: err=%v res=%+v", err, foreignGet)
	}
	if _, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: ops.OperationResourceURI(p2Op.ID)}); err == nil {
		t.Fatalf("foreign operation resource read expected error")
	}

	// 3. operations_list returns only p1's 2 ops.
	listRes, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "operations_list", Arguments: map[string]any{}})
	if err != nil || listRes.IsError {
		t.Fatalf("operations_list: err=%v res=%+v", err, listRes)
	}
	if len(decodeStructured(t, listRes)["items"].([]any)) != 2 {
		t.Fatalf("operations_list items = %d, want 2", len(decodeStructured(t, listRes)["items"].([]any)))
	}

	// 4. operation_confirm rejects destructive op with destructive_requires_human.
	destrConfirm, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "operation_confirm",
		Arguments: map[string]any{"op_id": destrOp.ID, "code": "AAAAAA"},
	})
	if err != nil || !destrConfirm.IsError {
		t.Fatalf("expected error confirming destructive op via tool_code")
	}
	if decodeStructured(t, destrConfirm)["error"].(map[string]any)["kind"] != "confirmation_denied" {
		t.Fatalf("error = %+v, want confirmation_denied", destrConfirm.StructuredContent)
	}

	// 5. operation_confirm approves writeOp via tool_code without leaking code.
	confirmRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "operation_confirm",
		Arguments: map[string]any{"op_id": writeOp.ID, "code": code},
	})
	if err != nil || confirmRes.IsError {
		t.Fatalf("operation_confirm: err=%v res=%+v", err, confirmRes)
	}
	confirmRaw, _ := json.Marshal(confirmRes.StructuredContent)
	if strings.Contains(string(confirmRaw), code) {
		t.Fatalf("operation_confirm leaked code %q", code)
	}
	if decodeStructured(t, confirmRes)["phase"] != "APPROVED" {
		t.Fatalf("phase = %v, want APPROVED", decodeStructured(t, confirmRes)["phase"])
	}

	// 6. Subscribe to destrOp and call operation_cancel -> notification delivered.
	destrURI := ops.OperationResourceURI(destrOp.ID)
	subCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := mcptest.Subscribe(subCtx, client, cs, destrURI); err != nil {
		t.Fatalf("Subscribe(destrOp): %v", err)
	}
	cancelRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "operation_cancel",
		Arguments: map[string]any{"op_id": destrOp.ID},
	})
	if err != nil || cancelRes.IsError || decodeStructured(t, cancelRes)["phase"] != "CANCELLED" {
		t.Fatalf("operation_cancel: err=%v res=%+v", err, cancelRes)
	}
	select {
	case uri := <-notifCh:
		if uri != destrURI {
			t.Errorf("notification URI = %q, want %q", uri, destrURI)
		}
	case <-time.After(2 * time.Second):
		t.Errorf("timed out waiting for operation resource notification")
	}
}
