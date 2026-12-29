package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/config"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/crm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
	"github.com/salacoste/threads-instagram-mcp/internal/intel"
	"github.com/salacoste/threads-instagram-mcp/internal/mcpserver"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/graph"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/transport"
)

// Deterministic semantic exit codes for `threads-instagram-mcp call` (FR-238).
const (
	exitCodeOK           = 0
	exitCodeInvalidInput = 2
	exitCodeAuth         = 3
	exitCodeQuota        = 4
	exitCodeConfirmation = 5
	exitCodeUpstream     = 6
)

func writeCallHelp(w io.Writer) {
	_, _ = fmt.Fprintln(w, "usage: threads-instagram-mcp call <tool> [flags]")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Call Flags:")
	_, _ = fmt.Fprintln(w, "  --args=JSON          JSON object of tool arguments (default: {})")
	_, _ = fmt.Fprintln(w, "  --args-file=PATH     Path to JSON file containing tool arguments (mutually exclusive with --args)")
	_, _ = fmt.Fprintln(w, "  --json               Emit machine-readable JSON output")
	_, _ = fmt.Fprintln(w, "  --dry-run            Pass dry_run=true to the tool for non-mutating preflight validation")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Server / Config Flags:")
	_, _ = fmt.Fprintln(w, "  --config=PATH        YAML config file path")
	_, _ = fmt.Fprintln(w, "  --db=URL             Database URL (sqlite:///path or postgres://host/db)")
	_, _ = fmt.Fprintln(w, "  --db-path=PATH       SQLite database path (alias for --db)")
	_, _ = fmt.Fprintln(w, "  --toolsets=LIST      Comma-separated enabled toolsets")
	_, _ = fmt.Fprintln(w, "  --tools=LIST         Comma-separated tool allowlist")
	_, _ = fmt.Fprintln(w, "  --readonly           Disable all write and destructive tools")
	_, _ = fmt.Fprintln(w, "  --enable-ig-dm       Enable Instagram Direct Messaging tools (ig.dm)")
	_, _ = fmt.Fprintln(w, "  --ig-dm-human-agent  Allow HUMAN_AGENT tag for 7-day Instagram DM window")
	_, _ = fmt.Fprintln(w, "  --log-level=LEVEL    Log level (debug|info|warn|error)")
	_, _ = fmt.Fprintln(w, "  --kek-file=PATH      Path to 0600 KEK file")
	_, _ = fmt.Fprintln(w, "  --confirm-tool-code  Enable opt-in local tool_code confirmation for writes")
	_, _ = fmt.Fprintln(w, "  --help, -h           Show help")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Exit Codes:")
	_, _ = fmt.Fprintln(w, "  0  Success")
	_, _ = fmt.Fprintln(w, "  2  Invalid input, arguments, config, or unknown/disabled tool")
	_, _ = fmt.Fprintln(w, "  3  Auth, missing scope, or re-authentication required")
	_, _ = fmt.Fprintln(w, "  4  Quota exceeded or rate limited")
	_, _ = fmt.Fprintln(w, "  5  Confirmation required/denied or policy violation (non-TTY writes fail closed)")
	_, _ = fmt.Fprintln(w, "  6  Upstream Meta error, circuit breaker open, or unavailable")
}

type callFlags struct {
	tool            string
	argsJSON        string
	argsSet         bool
	argsFile        string
	argsFileSet     bool
	jsonOutput      bool
	dryRun          bool
	kekFile         string
	confirmToolCode bool
	metaAppID       string
	metaAppSecret   string
	cfgArgs         []string
}

func runCallWithEnv(ctx context.Context, args []string, env map[string]string, stdin io.Reader, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	secReg := obs.DefaultRegistry()

	cf, showHelp, err := parseCallArgs(args, env)
	if showHelp {
		writeCallHelp(stdout)
		return exitCodeOK
	}
	if err != nil {
		writeCallError(stdout, stderr, secReg, cf.jsonOutput, errs.CodeInvalidArgument, err.Error())
		return exitCodeInvalidInput
	}

	argMap, err := loadCallArgMap(cf)
	if err != nil {
		writeCallError(stdout, stderr, secReg, cf.jsonOutput, errs.CodeInvalidArgument, err.Error())
		return exitCodeInvalidInput
	}

	if err := rejectSecretArgs(argMap); err != nil {
		writeCallError(stdout, stderr, secReg, cf.jsonOutput, errs.CodeInvalidArgument, err.Error())
		return exitCodeInvalidInput
	}

	cfg, err := loadConfig(cf.cfgArgs, env)
	if err != nil {
		writeCallError(stdout, stderr, secReg, cf.jsonOutput, errs.CodeInvalidArgument, err.Error())
		return exitCodeInvalidInput
	}
	cfg.Mode = "local"
	if cf.dryRun {
		cfg.DryRun = true
	}

	if cf.metaAppSecret != "" {
		secReg.Register(cf.metaAppSecret)
	}

	dbPath := cfg.DBPath
	if dbPath == "" {
		if home := env["HOME"]; home != "" {
			dbPath = filepath.Join(home, ".threads-instagram-mcp", "data.db")
		} else {
			dbPath = ":memory:"
		}
	}
	parsedDB, err := config.ParseDBURL(dbPath)
	if err != nil {
		writeCallError(stdout, stderr, secReg, cf.jsonOutput, errs.CodeInvalidArgument, err.Error())
		return exitCodeInvalidInput
	}
	if parsedDB.Scheme == "sqlite" && parsedDB.Path != "" && parsedDB.Path != ":memory:" && !strings.HasPrefix(parsedDB.Path, "file:") {
		if mkErr := os.MkdirAll(filepath.Dir(parsedDB.Path), 0o750); mkErr != nil {
			writeCallError(stdout, stderr, secReg, cf.jsonOutput, errs.CodeInternal, fmt.Sprintf("create db dir: %v", mkErr))
			return exitCodeUpstream
		}
	}

	db, err := store.Open(ctx, dbPath)
	if err != nil {
		writeCallError(stdout, stderr, secReg, cf.jsonOutput, errs.CodeUnavailable, fmt.Sprintf("open db: %v", err))
		return exitCodeUpstream
	}
	defer func() { _ = db.Close() }()

	if err := store.Migrate(ctx, db); err != nil {
		writeCallError(stdout, stderr, secReg, cf.jsonOutput, errs.CodeUnavailable, fmt.Sprintf("migrate db: %v", err))
		return exitCodeUpstream
	}

	srv, err := buildCallServer(ctx, cfg, cf, env, db, secReg, stderr)
	if err != nil {
		var ke *config.KeyError
		if errors.As(err, &ke) {
			writeCallError(stdout, stderr, secReg, cf.jsonOutput, errs.CodeInvalidArgument, ke.Error())
			return exitCodeInvalidInput
		}
		writeCallError(stdout, stderr, secReg, cf.jsonOutput, errs.CodeInternal, err.Error())
		return exitCodeUpstream
	}

	return invokeToolInProcess(ctx, srv, cf.tool, argMap, cf.jsonOutput, stdin, stdout, stderr, secReg)
}

func parseCallArgs(args []string, env map[string]string) (callFlags, bool, error) {
	cf := callFlags{
		kekFile:       strings.TrimSpace(env[config.EnvPrefix+"KEK_FILE"]),
		metaAppID:     strings.TrimSpace(env[config.EnvPrefix+"META_APP_ID"]),
		metaAppSecret: strings.TrimSpace(env[config.EnvPrefix+"META_APP_SECRET"]),
	}
	if raw := strings.TrimSpace(env[config.EnvPrefix+"CONFIRM_TOOL_CODE"]); raw != "" {
		if b, ok := parseSimpleBool(raw); ok {
			cf.confirmToolCode = b
		}
	}

	var positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if isHelpFlag(arg) {
			return cf, true, nil
		}
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}

		if val, next, matched, err := matchValueFlag(args, i, "args"); matched {
			if err != nil {
				return cf, false, err
			}
			cf.argsJSON = val
			cf.argsSet = true
			i = next
			continue
		}
		if val, next, matched, err := matchValueFlag(args, i, "args-file", "args_file"); matched {
			if err != nil {
				return cf, false, err
			}
			cf.argsFile = val
			cf.argsFileSet = true
			i = next
			continue
		}
		if val, next, matched, err := matchValueFlag(args, i, "kek-file", "kek_file"); matched {
			if err != nil {
				return cf, false, err
			}
			cf.kekFile = strings.TrimSpace(val)
			i = next
			continue
		}
		if val, next, matched, err := matchValueFlag(args, i, "meta-app-id", "meta_app_id"); matched {
			if err != nil {
				return cf, false, err
			}
			cf.metaAppID = strings.TrimSpace(val)
			i = next
			continue
		}
		if val, next, matched, err := matchValueFlag(args, i, "meta-app-secret", "meta_app_secret"); matched {
			if err != nil {
				return cf, false, err
			}
			cf.metaAppSecret = strings.TrimSpace(val)
			i = next
			continue
		}

		if matched, val, err := matchBoolFlag(arg, "json"); matched {
			if err != nil {
				return cf, false, err
			}
			cf.jsonOutput = val
			continue
		}
		if matched, val, err := matchBoolFlag(arg, "dry-run", "dry_run"); matched {
			if err != nil {
				return cf, false, err
			}
			cf.dryRun = val
			continue
		}
		if matched, val, err := matchBoolFlag(arg, "confirm-tool-code", "confirm_tool_code"); matched {
			if err != nil {
				return cf, false, err
			}
			cf.confirmToolCode = val
			continue
		}

		if strings.HasPrefix(arg, "-") {
			// Pass through standard config flags (--config, --db, --db-path, --readonly,
			// --enable-ig-dm, --ig-dm-human-agent, --toolsets, --log-level, etc.).
			cf.cfgArgs = append(cf.cfgArgs, arg)
			if !strings.Contains(arg, "=") && isValueConfigFlag(arg) && i+1 < len(args) {
				i++
				cf.cfgArgs = append(cf.cfgArgs, args[i])
			}
			continue
		}

		positional = append(positional, arg)
	}

	if cf.argsSet && cf.argsFileSet {
		return cf, false, errors.New("--args and --args-file are mutually exclusive")
	}
	if len(positional) == 0 {
		return cf, false, errors.New("missing tool name (usage: threads-instagram-mcp call <tool> [flags])")
	}
	if len(positional) > 1 {
		return cf, false, fmt.Errorf("unexpected extra argument %q", positional[1])
	}
	cf.tool = strings.TrimSpace(positional[0])
	if cf.tool == "" {
		return cf, false, errors.New("tool name must not be empty")
	}
	return cf, false, nil
}

func isValueConfigFlag(arg string) bool {
	trimmed := strings.TrimLeft(arg, "-")
	switch strings.ReplaceAll(trimmed, "-", "_") {
	case "config", "db", "db_path", "tools", "toolsets", "disabled_actions", "precreate_lead_minutes", "log_level", "mode", "public_url", "analytics_snapshot_interval_hours":
		return true
	default:
		return false
	}
}

func loadCallArgMap(cf callFlags) (map[string]any, error) {
	raw := "{}"
	switch {
	case cf.argsFileSet:
		b, err := os.ReadFile(cf.argsFile) // #nosec G304 -- user-provided --args-file path
		if err != nil {
			return nil, fmt.Errorf("read --args-file %q: %w", cf.argsFile, err)
		}
		raw = string(b)
	case cf.argsSet:
		raw = cf.argsJSON
	}

	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return map[string]any{}, nil
	}

	var parsed any
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&parsed); err != nil {
		return nil, fmt.Errorf("invalid JSON arguments: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, errors.New("invalid JSON arguments: trailing data after JSON object")
	}
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil, errors.New("arguments must be a JSON object")
	}
	return obj, nil
}

var forbiddenArgKeys = map[string]struct{}{
	"token":         {},
	"access_token":  {},
	"refresh_token": {},
	"client_secret": {},
	"app_secret":    {},
	"kek":           {},
	"password":      {},
}

var secretTokenPrefixes = []string{
	"THAA",
	"EAAB",
	"EAAG",
	"EAAC",
	"IGQV",
	"IGAA",
	"Bearer ",
}

func rejectSecretArgs(v any) error {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if _, banned := forbiddenArgKeys[strings.ToLower(strings.TrimSpace(k))]; banned {
				return fmt.Errorf("raw secret/token field %q is not allowed in --args; use accounts import/connect instead", k)
			}
			if err := rejectSecretArgs(val); err != nil {
				return err
			}
		}
	case []any:
		for _, elem := range x {
			if err := rejectSecretArgs(elem); err != nil {
				return err
			}
		}
	case string:
		s := strings.TrimSpace(x)
		if len(s) >= 24 {
			for _, pfx := range secretTokenPrefixes {
				if strings.HasPrefix(s, pfx) {
					return errors.New("raw token-like value is not allowed in --args; use accounts import/connect instead")
				}
			}
		}
	}
	return nil
}

func buildCallServer(
	ctx context.Context,
	cfg config.Config,
	cf callFlags,
	env map[string]string,
	db *store.DB,
	secReg *obs.SecretRegistry,
	stderr io.Writer,
) (*mcpserver.Server, error) {
	clk := clock.Real{}
	ids := idgen.NewULID(clk, nil)
	logger := obs.NewLogger(io.Discard, parseLogLevel(cfg.LogLevel))

	var (
		tokStore *accounts.TokenStore
		vault    *secrets.Vault
		crmEnv   *secrets.Envelope
		stateKey []byte
		pepper   []byte
	)
	if kp, kErr := resolveKEKProvider(cf.kekFile, secrets.EnvKEKVar, env, false); kErr == nil {
		if validateKEKProvider(ctx, kp) == nil {
			envlp := secrets.NewEnvelope(kp)
			crmEnv = envlp
			vault = secrets.NewVault(db, envlp, clk)
			tokStore = accounts.NewTokenStore(db, envlp, clk, secReg)
			if sk, err := loadOrCreateVaultKey(ctx, vault, vaultKeyConfirmState, secReg); err == nil {
				stateKey = sk
			}
			if pk, err := loadOrCreateVaultKey(ctx, vault, vaultKeyCodePepper, secReg); err == nil {
				pepper = pk
			}
		}
	}
	if len(stateKey) == 0 {
		stateKey = make([]byte, 32)
		if _, err := rand.Read(stateKey); err != nil {
			return nil, fmt.Errorf("generate confirm state key: %w", err)
		}
	}
	if len(pepper) == 0 {
		pepper = make([]byte, 32)
		if _, err := rand.Read(pepper); err != nil {
			return nil, fmt.Errorf("generate confirm code pepper: %w", err)
		}
	}

	effToolsets, tsErr := resolveEffectiveToolsets(cfg)
	if tsErr != nil {
		return nil, tsErr
	}
	ruploadClient := newRuploadClient(env)

	metaBaseURL := strings.TrimSpace(env["THREADS_INSTAGRAM_MCP_META_BASE_URL"])
	auditLog := audit.NewLog(db, audit.WithClock(clk), audit.WithRegistry(secReg))
	acctReg := accounts.NewRegistry(
		db,
		tokStore,
		clk,
		ids,
		accounts.WithRequiredToolsets(effToolsets),
		accounts.WithIGBaseURL(metaBaseURL),
	)
	thClient := threads.New(&graph.Client{
		BaseURL:   metaBaseURL,
		Doer:      &http.Client{Timeout: 30 * time.Second},
		Clock:     clk,
		AppSecret: cf.metaAppSecret,
	})
	connector := accounts.NewConnector(db, acctReg, tokStore, thClient, clk, accounts.OAuthConfig{
		ClientID:        cf.metaAppID,
		ClientSecret:    cf.metaAppSecret,
		DefaultToolsets: effToolsets,
	})

	ledger := quota.NewLedger(db, clk, ids, nil)
	breaker := quota.NewBreaker(db, ledger, clk, auditLog, quota.BreakerConfig{})
	limitSrc := appLimitSource{accounts: acctReg, threads: thClient, db: db}
	guard := quota.NewGuard(db, ledger, limitSrc, clk, quota.GuardConfig{}, quota.WithBreaker(breaker), quota.WithLogger(logger))

	stateCodec := confirm.NewStateCodec(stateKey)
	gate := confirm.NewGate(stateKey)
	codes := confirm.NewCodes(db, clk, pepper, secReg)

	var proxyNotif func(context.Context, domain.Notification) error
	notifAdapter := appNotifierFunc(func(nCtx context.Context, n domain.Notification) error {
		if proxyNotif != nil {
			return proxyNotif(nCtx, n)
		}
		return nil
	})
	var proxyAudit func(context.Context, ops.AuditEvent) error
	auditAdapter := appOpsAuditFunc(func(aCtx context.Context, ev ops.AuditEvent) error {
		if proxyAudit != nil {
			return proxyAudit(aCtx, ev)
		}
		return nil
	})

	opsSvc := ops.New(db, clk, ids, appQuotaReleaser{ledger: ledger, db: db},
		ops.WithCodes(codes),
		ops.WithNotifier(notifAdapter),
		ops.WithAuditHook(auditAdapter),
	)
	igClientFactory := func(callCtx context.Context, accountID string) (instagram.Client, error) {
		client, _, igErr := acctReg.IGClient(callCtx, domain.AccountID(accountID))
		return client, igErr
	}
	executor := publish.NewExecutor(publish.ExecutorDeps{
		DB:                    db,
		API:                   thClient,
		Accounts:              acctReg,
		Quota:                 ledger,
		Guard:                 guard,
		Clock:                 clk,
		Notifier:              notifAdapter,
		AuditHook:             auditAdapter,
		IGClientFactory:       igClientFactory,
		IGDMHumanAgentEnabled: cfg.IGDM.HumanAgentEnabled,
	}).WithRemoteMode(cfg.Mode == "remote").WithRuploadClient(ruploadClient)
	reconciler := publish.NewReconciler(publish.ReconcilerDeps{
		DB:              db,
		API:             thClient,
		Accounts:        acctReg,
		Quota:           ledger,
		Guard:           guard,
		Clock:           clk,
		Notifier:        notifAdapter,
		AuditHook:       auditAdapter,
		IGClientFactory: igClientFactory,
	})

	var crmStore *crm.Store
	if crmEnv != nil {
		crmStore = crm.NewStore(db,
			crm.WithClock(clk),
			crm.WithIDGen(ids),
			crm.WithEnvelope(crmEnv),
			crm.WithVault(vault),
			crm.WithAudit(auditLog),
			crm.WithSecretRegistry(secReg),
		)
	}
	oembedClient := newOEmbedClient(metaBaseURL, clk)
	adLibraryClient := newAdLibraryClient(metaBaseURL, clk)
	intelUsage := intel.NewUsageTracker(0)

	srv, err := mcpserver.New(mcpserver.Options{
		Version:         defaultVersion,
		Commit:          defaultCommit,
		Config:          cfg,
		Clock:           clk,
		DB:              db,
		Accounts:        acctReg,
		Connector:       connector,
		Threads:         thClient,
		Ops:             opsSvc,
		Gate:            &gate,
		Codes:           codes,
		Quota:           ledger,
		Audit:           auditLog,
		ToolCodeEnabled: cf.confirmToolCode,
		Stderr:          stderr,
		Logger:          logger,
		Guard:           guard,
		Breaker:         breaker,
		Executor:        executor,
		Reconciler:      reconciler,
		StateCodec:      &stateCodec,
		DryRun:          cfg.DryRun || cf.dryRun,
		DisabledActions: cfg.Policy.DisabledActions,
		RuploadClient:   ruploadClient,
		EnableMCPUI:     cfg.EnableMCPUI,
		IGAutoDMEnabled: cfg.IGDM.AutoDMEnabled,
		OEmbed:          oembedClient,
		CRM:             crmStore,
		AdLibrary:       adLibraryClient,
		Vault:           vault,
		IntelUsage:      intelUsage,
	})
	if err != nil {
		return nil, err
	}
	proxyNotif = srv.Notify
	proxyAudit = srv.OpsAuditHook().RecordOpEvent
	return srv, nil
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      any    `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcTextContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type rpcInputRequest struct {
	Method string `json:"method"`
	Params struct {
		Mode    string `json:"mode"`
		Message string `json:"message"`
		URL     string `json:"url"`
	} `json:"params"`
}

type rpcCallToolResult struct {
	Content           []rpcTextContent           `json:"content"`
	StructuredContent json.RawMessage            `json:"structuredContent"`
	IsError           bool                       `json:"isError"`
	InputRequests     map[string]rpcInputRequest `json:"inputRequests"`
	RequestState      string                     `json:"requestState"`
}

func invokeToolInProcess(
	ctx context.Context,
	srv *mcpserver.Server,
	toolName string,
	argMap map[string]any,
	jsonOutput bool,
	stdin io.Reader,
	stdout, stderr io.Writer,
	secReg *obs.SecretRegistry,
) int {
	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	clientToSrvR, clientToSrvW := io.Pipe()
	srvToClientR, srvToClientW := io.Pipe()

	srvDone := make(chan struct{})
	go func() {
		defer close(srvDone)
		_ = transport.ServeStdio(callCtx, srv, clientToSrvR, srvToClientW)
		_ = srvToClientW.Close()
	}()
	defer func() {
		_ = clientToSrvW.Close()
		_ = srvToClientR.Close()
		cancel()
		<-srvDone
	}()

	reader := bufio.NewReader(srvToClientR)
	interactive := isInteractiveTTY(stdin)

	caps := map[string]any{}
	if interactive {
		caps["elicitation"] = map[string]any{"form": map[string]any{}}
	}

	if err := sendRPC(clientToSrvW, rpcRequest{
		JSONRPC: "2.0",
		ID:      1,
		Method:  "initialize",
		Params: map[string]any{
			"protocolVersion": mcpserver.EraModern,
			"capabilities":    caps,
			"clientInfo": map[string]any{
				"name":    "threads-instagram-mcp-cli",
				"version": defaultVersion,
			},
		},
	}); err != nil {
		writeCallError(stdout, stderr, secReg, jsonOutput, errs.CodeInternal, fmt.Sprintf("init mcp session: %v", err))
		return exitCodeUpstream
	}
	initResp, err := readRPCResponse(reader, "1")
	if err != nil || initResp.Error != nil {
		msg := "failed to initialize in-process MCP session"
		if err != nil {
			msg = err.Error()
		} else if initResp.Error != nil {
			msg = initResp.Error.Message
		}
		writeCallError(stdout, stderr, secReg, jsonOutput, errs.CodeInternal, msg)
		return exitCodeUpstream
	}

	if err := sendRPC(clientToSrvW, rpcRequest{
		JSONRPC: "2.0",
		Method:  "notifications/initialized",
	}); err != nil {
		writeCallError(stdout, stderr, secReg, jsonOutput, errs.CodeInternal, fmt.Sprintf("send initialized: %v", err))
		return exitCodeUpstream
	}

	reqID := 2
	params := map[string]any{
		"name":      toolName,
		"arguments": argMap,
	}

	for round := 0; round < 2; round++ {
		if err := sendRPC(clientToSrvW, rpcRequest{
			JSONRPC: "2.0",
			ID:      reqID,
			Method:  "tools/call",
			Params:  params,
		}); err != nil {
			writeCallError(stdout, stderr, secReg, jsonOutput, errs.CodeInternal, fmt.Sprintf("send tools/call: %v", err))
			return exitCodeUpstream
		}

		resp, err := readRPCResponse(reader, fmt.Sprintf("%d", reqID))
		if err != nil {
			writeCallError(stdout, stderr, secReg, jsonOutput, errs.CodeInternal, fmt.Sprintf("read tools/call response: %v", err))
			return exitCodeUpstream
		}
		if resp.Error != nil {
			code := errs.CodeInternal
			exitCode := exitCodeUpstream
			if resp.Error.Code == -32602 || resp.Error.Code == -32601 || strings.Contains(strings.ToLower(resp.Error.Message), "unknown tool") {
				code = errs.CodeInvalidArgument
				exitCode = exitCodeInvalidInput
			}
			writeCallError(stdout, stderr, secReg, jsonOutput, code, resp.Error.Message)
			return exitCode
		}

		var res rpcCallToolResult
		if err := json.Unmarshal(resp.Result, &res); err != nil {
			writeCallError(stdout, stderr, secReg, jsonOutput, errs.CodeInternal, fmt.Sprintf("decode tool result: %v", err))
			return exitCodeUpstream
		}

		if len(res.InputRequests) > 0 {
			if !interactive || round > 0 {
				writeCallError(
					stdout, stderr, secReg, jsonOutput,
					errs.CodeConfirmationDenied,
					"tool requires human confirmation, which is unavailable in a non-interactive shell; pass --dry-run or run in an interactive TTY",
				)
				return exitCodeConfirmation
			}

			reqKey, promptMsg := extractConfirmationPrompt(res.InputRequests)
			approved := promptTTYConfirmation(stdin, stderr, secReg.RedactString(promptMsg))
			decision := "reject"
			if approved {
				decision = "approve"
			}

			reqID++
			params = map[string]any{
				"name":         toolName,
				"arguments":    argMap,
				"requestState": res.RequestState,
				"inputResponses": map[string]any{
					reqKey: map[string]any{
						"action": "accept",
						"content": map[string]any{
							"decision": decision,
						},
					},
				},
			}
			continue
		}

		if res.IsError {
			return handleToolErrorResult(res, jsonOutput, stdout, stderr, secReg)
		}

		writeToolSuccessResult(res, jsonOutput, stdout, secReg)
		return exitCodeOK
	}

	writeCallError(stdout, stderr, secReg, jsonOutput, errs.CodeConfirmationDenied, "confirmation did not complete")
	return exitCodeConfirmation
}

func sendRPC(w io.Writer, msg rpcRequest) error {
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	_, err = w.Write(b)
	return err
}

func readRPCResponse(r *bufio.Reader, wantID string) (rpcResponse, error) {
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return rpcResponse{}, err
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}
		var resp rpcResponse
		if err := json.Unmarshal(trimmed, &resp); err != nil {
			return rpcResponse{}, err
		}
		// Skip server-to-client notifications (no ID).
		if len(resp.ID) == 0 || string(bytes.TrimSpace(resp.ID)) == "null" {
			continue
		}
		if strings.Trim(string(bytes.TrimSpace(resp.ID)), `"`) == wantID {
			return resp, nil
		}
	}
}

func extractConfirmationPrompt(reqs map[string]rpcInputRequest) (string, string) {
	if formReq, ok := reqs["form"]; ok {
		return "form", formReq.Params.Message
	}
	for k, v := range reqs {
		if v.Params.Message != "" {
			return k, v.Params.Message
		}
		return k, "Confirm this operation?"
	}
	return "form", "Confirm this operation?"
}

func promptTTYConfirmation(stdin io.Reader, stderr io.Writer, msg string) bool {
	if msg != "" {
		_, _ = fmt.Fprintln(stderr, msg)
	}
	_, _ = fmt.Fprint(stderr, "Approve this action? [y/N]: ")
	if stdin == nil {
		return false
	}
	sc := bufio.NewScanner(stdin)
	if !sc.Scan() {
		return false
	}
	ans := strings.ToLower(strings.TrimSpace(sc.Text()))
	return ans == "y" || ans == "yes"
}

func isInteractiveTTY(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok || f == nil {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

func handleToolErrorResult(res rpcCallToolResult, jsonOutput bool, stdout, stderr io.Writer, secReg *obs.SecretRegistry) int {
	var env errs.Envelope
	if len(res.StructuredContent) > 0 {
		_ = json.Unmarshal(res.StructuredContent, &env)
	}
	code := env.Error.Kind
	exitCode := exitCodeForErrorKind(code)

	if jsonOutput {
		if len(res.StructuredContent) > 0 {
			redacted := obs.RedactJSONWith(res.StructuredContent, secReg)
			_, _ = fmt.Fprintln(stdout, string(redacted))
			return exitCode
		}
		msg := firstTextContent(res.Content)
		writeCallError(stdout, stderr, secReg, true, code, msg)
		return exitCode
	}

	text := firstTextContent(res.Content)
	if text == "" {
		text = fmt.Sprintf("%s: %s", code, env.Error.Message)
	}
	_, _ = fmt.Fprintf(stderr, "error: %s\n", secReg.RedactString(text))
	return exitCode
}

func writeToolSuccessResult(res rpcCallToolResult, jsonOutput bool, stdout io.Writer, secReg *obs.SecretRegistry) {
	if len(res.StructuredContent) > 0 {
		redacted := obs.RedactJSONWith(res.StructuredContent, secReg)
		if jsonOutput {
			_, _ = fmt.Fprintln(stdout, string(redacted))
			return
		}
		var pretty bytes.Buffer
		if err := json.Indent(&pretty, redacted, "", "  "); err == nil {
			_, _ = fmt.Fprintln(stdout, pretty.String())
			return
		}
		_, _ = fmt.Fprintln(stdout, string(redacted))
		return
	}

	text := firstTextContent(res.Content)
	if jsonOutput {
		if json.Valid([]byte(text)) {
			_, _ = fmt.Fprintln(stdout, string(obs.RedactJSONWith([]byte(text), secReg)))
			return
		}
		b, _ := json.Marshal(map[string]string{"text": secReg.RedactString(text)})
		_, _ = fmt.Fprintln(stdout, string(b))
		return
	}
	_, _ = fmt.Fprintln(stdout, secReg.RedactString(text))
}

func writeCallError(stdout, stderr io.Writer, secReg *obs.SecretRegistry, jsonOutput bool, code errs.Code, msg string) {
	if code == "" {
		code = errs.CodeInternal
	}
	cleanMsg := secReg.RedactString(msg)
	if jsonOutput {
		payload := errs.Envelope{
			Error: errs.ErrorBody{
				Kind:    code,
				Message: cleanMsg,
			},
		}
		b, err := json.Marshal(payload)
		if err == nil {
			_, _ = fmt.Fprintln(stdout, string(obs.RedactJSONWith(b, secReg)))
			return
		}
	}
	_, _ = fmt.Fprintf(stderr, "call error (%s): %s\n", code, cleanMsg)
}

func firstTextContent(content []rpcTextContent) string {
	for _, c := range content {
		if c.Text != "" {
			return c.Text
		}
	}
	return ""
}

// exitCodeForErrorKind maps domain error codes to deterministic CLI exit codes (FR-238).
func exitCodeForErrorKind(code errs.Code) int {
	switch code {
	case errs.CodeInvalidArgument,
		errs.CodeMediaInvalid,
		errs.CodeNotFound,
		errs.CodeToolDisabled,
		errs.CodeUnsupportedProfile:
		return exitCodeInvalidInput

	case errs.CodeReauthRequired,
		errs.CodeMissingScope,
		errs.CodeAccountRequired,
		errs.CodeAccountIneligible,
		errs.CodeKEKUnavailable,
		errs.Code("auth_required"):
		return exitCodeAuth

	case errs.CodeQuotaExceeded,
		errs.CodeRateLimited:
		return exitCodeQuota

	case errs.CodeConfirmationDenied,
		errs.CodeConfirmationMismatch,
		errs.CodeConfirmationCodeInvalid,
		errs.CodeApprovalExpired,
		errs.CodeApprovalUsed,
		errs.CodePolicyViolation,
		errs.CodeURLBlocked,
		errs.Code("confirmation_required"):
		return exitCodeConfirmation

	case errs.CodeUpstreamError,
		errs.CodeCircuitOpen,
		errs.CodeUnavailable,
		errs.CodeInternal,
		errs.CodeConflict,
		errs.CodeMediaUnreachable:
		return exitCodeUpstream

	default:
		return exitCodeUpstream
	}
}
