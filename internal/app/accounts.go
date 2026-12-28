package app

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/graph"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
)

func writeAccountsHelp(w io.Writer) {
	_, _ = fmt.Fprintln(w, "usage: threads-instagram-mcp accounts <connect|import|import-token|list> [flags]")
	_, _ = fmt.Fprintln(w, "  accounts connect --platform=instagram --profile=fb_login_page|ig_login [--db=URL] [--db-path=PATH] [--kek-file=PATH] [--base-url=URL] [--authorize-url=URL] [--client-id=ID] [--client-secret=SECRET] [--redirect-uri=URI] [--listen=ADDR] [--code=CODE] [--principal=ID] [--help|-h]")
	_, _ = fmt.Fprintln(w, "  accounts import [--platform=threads|instagram] [--profile=unified] [--db=URL] [--db-path=PATH] [--kek-file=PATH] [--token-stdin|--token-env=VAR] [--base-url=URL] [--label=HANDLE|--account-label=HANDLE] [--principal=ID] [--skip-verify] [--help|-h]")
	_, _ = fmt.Fprintln(w, "  accounts import-token --platform=instagram --profile=unified [--db=URL] [--db-path=PATH] [--kek-file=PATH] [--base-url=URL] [--principal=ID] [--help|-h]")
	_, _ = fmt.Fprintln(w, "  accounts list [--db=URL] [--db-path=PATH] [--principal=ID] [--help|-h]")
}

func runAccounts(ctx context.Context, args []string, env map[string]string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) > 0 && isHelpFlag(args[0]) {
		writeAccountsHelp(stdout)
		return 0
	}
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, "usage: threads-instagram-mcp accounts <connect|import|import-token|list> [flags...]")
		return 2
	}
	switch args[0] {
	case "connect":
		return runAccountsConnect(ctx, args[1:], env, stdout, stderr)
	case "import":
		return runAccountsImport(ctx, false, args[1:], env, stdin, stdout, stderr)
	case "import-token":
		return runAccountsImport(ctx, true, args[1:], env, stdin, stdout, stderr)
	case "list":
		return runAccountsList(ctx, args[1:], env, stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "unknown accounts subcommand %q; use one of: connect, import, import-token, list\n", args[0])
		return 2
	}
}

func runAccountsConnect(ctx context.Context, args []string, env map[string]string, stdout, stderr io.Writer) int {
	var (
		platform     = accounts.PlatformInstagram
		profileStr   string
		dbPath       string
		kekFile      string
		baseURL      string
		authorizeURL string
		clientID     string
		clientSecret string
		redirectURI  string
		listenAddr   = "127.0.0.1:0"
		code         string
		principal    = "local"
	)

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if isHelpFlag(arg) {
			writeAccountsHelp(stdout)
			return 0
		}
		switch {
		case arg == "--platform" || arg == "-platform":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "error: missing value for --platform")
				return 2
			}
			i++
			platform = args[i]
		case strings.HasPrefix(arg, "--platform="):
			platform = strings.TrimPrefix(arg, "--platform=")
		case strings.HasPrefix(arg, "-platform="):
			platform = strings.TrimPrefix(arg, "-platform=")

		case arg == "--profile" || arg == "-profile":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "error: missing value for --profile")
				return 2
			}
			i++
			profileStr = args[i]
		case strings.HasPrefix(arg, "--profile="):
			profileStr = strings.TrimPrefix(arg, "--profile=")
		case strings.HasPrefix(arg, "-profile="):
			profileStr = strings.TrimPrefix(arg, "-profile=")

		case arg == "--db" || arg == "-db" || arg == "--db-path" || arg == "-db-path":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintf(stderr, "error: missing value for %s\n", arg)
				return 2
			}
			i++
			dbPath = args[i]
		case strings.HasPrefix(arg, "--db="):
			dbPath = strings.TrimPrefix(arg, "--db=")
		case strings.HasPrefix(arg, "-db="):
			dbPath = strings.TrimPrefix(arg, "-db=")
		case strings.HasPrefix(arg, "--db-path="):
			dbPath = strings.TrimPrefix(arg, "--db-path=")
		case strings.HasPrefix(arg, "-db-path="):
			dbPath = strings.TrimPrefix(arg, "-db-path=")

		case arg == "--kek-file" || arg == "-kek-file":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "error: missing value for --kek-file")
				return 2
			}
			i++
			kekFile = args[i]
		case strings.HasPrefix(arg, "--kek-file="):
			kekFile = strings.TrimPrefix(arg, "--kek-file=")
		case strings.HasPrefix(arg, "-kek-file="):
			kekFile = strings.TrimPrefix(arg, "-kek-file=")

		case arg == "--base-url" || arg == "-base-url":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "error: missing value for --base-url")
				return 2
			}
			i++
			baseURL = args[i]
		case strings.HasPrefix(arg, "--base-url="):
			baseURL = strings.TrimPrefix(arg, "--base-url=")
		case strings.HasPrefix(arg, "-base-url="):
			baseURL = strings.TrimPrefix(arg, "-base-url=")

		case arg == "--authorize-url" || arg == "-authorize-url":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "error: missing value for --authorize-url")
				return 2
			}
			i++
			authorizeURL = args[i]
		case strings.HasPrefix(arg, "--authorize-url="):
			authorizeURL = strings.TrimPrefix(arg, "--authorize-url=")
		case strings.HasPrefix(arg, "-authorize-url="):
			authorizeURL = strings.TrimPrefix(arg, "-authorize-url=")

		case arg == "--client-id" || arg == "-client-id":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "error: missing value for --client-id")
				return 2
			}
			i++
			clientID = args[i]
		case strings.HasPrefix(arg, "--client-id="):
			clientID = strings.TrimPrefix(arg, "--client-id=")
		case strings.HasPrefix(arg, "-client-id="):
			clientID = strings.TrimPrefix(arg, "-client-id=")

		case arg == "--client-secret" || arg == "-client-secret":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "error: missing value for --client-secret")
				return 2
			}
			i++
			clientSecret = args[i]
		case strings.HasPrefix(arg, "--client-secret="):
			clientSecret = strings.TrimPrefix(arg, "--client-secret=")
		case strings.HasPrefix(arg, "-client-secret="):
			clientSecret = strings.TrimPrefix(arg, "-client-secret=")

		case arg == "--redirect-uri" || arg == "-redirect-uri":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "error: missing value for --redirect-uri")
				return 2
			}
			i++
			redirectURI = args[i]
		case strings.HasPrefix(arg, "--redirect-uri="):
			redirectURI = strings.TrimPrefix(arg, "--redirect-uri=")
		case strings.HasPrefix(arg, "-redirect-uri="):
			redirectURI = strings.TrimPrefix(arg, "-redirect-uri=")

		case arg == "--listen" || arg == "-listen":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "error: missing value for --listen")
				return 2
			}
			i++
			listenAddr = args[i]
		case strings.HasPrefix(arg, "--listen="):
			listenAddr = strings.TrimPrefix(arg, "--listen=")
		case strings.HasPrefix(arg, "-listen="):
			listenAddr = strings.TrimPrefix(arg, "-listen=")

		case arg == "--code" || arg == "-code":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "error: missing value for --code")
				return 2
			}
			i++
			code = args[i]
		case strings.HasPrefix(arg, "--code="):
			code = strings.TrimPrefix(arg, "--code=")
		case strings.HasPrefix(arg, "-code="):
			code = strings.TrimPrefix(arg, "-code=")

		case arg == "--principal" || arg == "-principal":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "error: missing value for --principal")
				return 2
			}
			i++
			principal = args[i]
		case strings.HasPrefix(arg, "--principal="):
			principal = strings.TrimPrefix(arg, "--principal=")
		case strings.HasPrefix(arg, "-principal="):
			principal = strings.TrimPrefix(arg, "-principal=")

		default:
			_, _ = fmt.Fprintf(stderr, "error: unknown flag or argument %q for accounts connect\n", strings.SplitN(arg, "=", 2)[0])
			return 2
		}
	}

	if platform != accounts.PlatformInstagram {
		_, _ = fmt.Fprintf(stderr, "error: accounts connect supports --platform=instagram (got %q)\n", platform)
		return 2
	}
	profile := domain.AuthProfile(strings.TrimSpace(profileStr))
	if profile != domain.AuthFBLoginPage && profile != domain.AuthIGLogin {
		_, _ = fmt.Fprintf(stderr, "error: invalid_argument: --profile must be fb_login_page or ig_login (got %q)\n", profileStr)
		return 2
	}

	reg := obs.NewSecretRegistry()
	if clientSecret != "" {
		reg.Register(clientSecret)
	}
	if code != "" {
		reg.Register(code)
	}

	kekProvider, err := resolveKEKProvider(kekFile, secrets.EnvKEKVar, env, true)
	if err != nil {
		writeKEKError(stderr, "accounts connect", err)
		return 2
	}
	if err := validateKEKProvider(ctx, kekProvider); err != nil {
		writeKEKError(stderr, "accounts connect", err)
		return 2
	}

	db, err := openAndMigrateCLIDB(ctx, dbPath, env)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: open db: %s\n", reg.RedactString(err.Error()))
		return 1
	}
	defer func() { _ = db.Close() }()

	if baseURL == "" {
		baseURL = strings.TrimSpace(env["THREADS_INSTAGRAM_MCP_META_BASE_URL"])
	}
	if authorizeURL == "" {
		authorizeURL = strings.TrimSpace(env["THREADS_INSTAGRAM_MCP_META_AUTHORIZE_URL"])
	}

	clk := clock.Real{}
	envelope := secrets.NewEnvelope(kekProvider)
	tokenStore := accounts.NewTokenStore(db, envelope, clk, reg)
	auditLog := audit.NewLog(db, audit.WithClock(clk), audit.WithRegistry(reg))
	registry := accounts.NewRegistry(
		db,
		tokenStore,
		clk,
		nil,
		accounts.WithIGBaseURL(baseURL),
		accounts.WithAuditLog(auditLog),
	)

	if profile == domain.AuthIGLogin {
		hasApp, err := registry.HasIGLoginApp(ctx)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: lookup ig_login app: %s\n", reg.RedactString(err.Error()))
			return 1
		}
		if !hasApp {
			_, _ = fmt.Fprintln(stderr, "error: invalid_argument: Instagram Login works only for apps created before November 2026; use fb_login_page or unified")
			return 2
		}
	}

	// If no --code was provided, start a local loopback OAuth callback listener and wait for browser redirect.
	if code == "" {
		var errCode int
		code, redirectURI, errCode = waitForLocalOAuthCallback(ctx, profile, authorizeURL, baseURL, clientID, redirectURI, listenAddr, stderr)
		if errCode != 0 {
			return errCode
		}
		reg.Register(code)
	}

	refs, err := registry.ConnectInstagram(ctx, profile, accounts.Credential{
		PrincipalID:  principal,
		Code:         code,
		RedirectURI:  redirectURI,
		ClientID:     clientID,
		ClientSecret: clientSecret,
	})
	if err != nil {
		return writeCLIAppError(stderr, reg, "connect instagram", err)
	}

	outAccts := make([]accounts.Account, 0, len(refs))
	for _, ref := range refs {
		acct, err := registry.Get(ctx, principal, ref.ID)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: load account: %s\n", reg.RedactString(err.Error()))
			return 1
		}
		if _, err := auditLog.Append(ctx, audit.Entry{
			PrincipalID: acct.PrincipalID,
			Actor:       "cli",
			Action:      audit.ActAccountConnect,
			Target:      acct.ID,
			Detail: map[string]any{
				"platform":     acct.Platform,
				"auth_profile": acct.AuthProfile,
				"handle":       acct.Handle,
				"source":       accounts.TokenSourceOAuth,
				"scopes":       acct.Scopes,
			},
		}); err != nil {
			_, _ = fmt.Fprintf(stderr, "error: audit log append: %s\n", reg.RedactString(err.Error()))
			return 1
		}
		outAccts = append(outAccts, acct)
	}

	b, err := json.MarshalIndent(outAccts, "", "  ")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: marshal account summary: %s\n", reg.RedactString(err.Error()))
		return 1
	}
	_, _ = fmt.Fprintln(stdout, reg.RedactString(string(b)))
	return 0
}

func waitForLocalOAuthCallback(
	ctx context.Context,
	profile domain.AuthProfile,
	authorizeURL, baseURL, clientID, redirectURI, listenAddr string,
	stderr io.Writer,
) (string, string, int) {
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: listen callback %s: %v\n", listenAddr, err)
		return "", "", 1
	}
	defer func() { _ = ln.Close() }()

	if redirectURI == "" {
		redirectURI = fmt.Sprintf("http://%s/oauth/meta/callback", ln.Addr().String())
	}

	var stateBuf [16]byte
	if _, err := rand.Read(stateBuf[:]); err != nil {
		_, _ = fmt.Fprintf(stderr, "error: generate state: %v\n", err)
		return "", "", 1
	}
	state := hex.EncodeToString(stateBuf[:])

	authBase := strings.TrimSpace(authorizeURL)
	if authBase == "" {
		if baseURL != "" {
			authBase = strings.TrimRight(baseURL, "/") + "/dialog/oauth"
		} else {
			authBase = instagram.AuthorizeBaseURL(profile)
		}
	}
	u, err := url.Parse(authBase)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: invalid authorize URL: %v\n", err)
		return "", "", 2
	}
	prof, _ := instagram.ProfileFor(profile)
	q := u.Query()
	if clientID == "" {
		clientID = "ig_app"
	}
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("state", state)
	q.Set("response_type", "code")
	q.Set("scope", strings.Join(prof.ToolScopes["ig_publish"], ","))
	u.RawQuery = q.Encode()

	type cbResult struct {
		code string
		err  error
	}
	done := make(chan cbResult, 1)

	mux := http.NewServeMux()
	mux.HandleFunc("/oauth/meta/callback", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		rq := r.URL.Query()
		if oauthErr := rq.Get("error"); oauthErr != "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, "<!doctype html><html><body><h1>Authorization denied</h1><p>%s</p></body></html>", html.EscapeString(oauthErr))
			select {
			case done <- cbResult{err: fmt.Errorf("oauth error: %s", oauthErr)}:
			default:
			}
			return
		}
		if rq.Get("state") != state {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("<!doctype html><html><body><h1>Invalid state</h1></body></html>"))
			return
		}
		cbCode := strings.TrimSpace(rq.Get("code"))
		if cbCode == "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("<!doctype html><html><body><h1>Missing code</h1></body></html>"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("<!doctype html><html><body><h1>Instagram account connected</h1><p>You may close this window.</p></body></html>"))
		select {
		case done <- cbResult{code: cbCode}:
		default:
		}
	})

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = srv.Serve(ln)
	}()
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	_, _ = fmt.Fprintf(stderr, "AUTHORIZE_URL=%s\n", u.String())

	select {
	case res := <-done:
		if res.err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", res.err)
			return "", "", 1
		}
		return res.code, redirectURI, 0
	case <-ctx.Done():
		_, _ = fmt.Fprintf(stderr, "error: oauth callback cancelled: %v\n", ctx.Err())
		return "", "", 1
	}
}

func runAccountsImport(ctx context.Context, isImportToken bool, args []string, env map[string]string, stdin io.Reader, stdout, stderr io.Writer) int {
	var (
		platform   = accounts.PlatformThreads
		profileStr string
		dbPath     string
		kekFile    string
		tokenStdin bool
		tokenEnv   string
		baseURL    string
		label      string
		principal  = "local"
		skipVerify bool
	)

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if isHelpFlag(arg) {
			writeAccountsHelp(stdout)
			return 0
		}
		switch {
		// Explicitly reject passing raw tokens in argv (ps/history leak). Never echo the value!
		case arg == "--token" || arg == "-token" || strings.HasPrefix(arg, "--token=") || strings.HasPrefix(arg, "-token="):
			_, _ = fmt.Fprintln(stderr, "error: --token flag is forbidden to prevent leaking secrets in argv; pass --token-stdin or --token-env=VAR instead")
			return 2

		case arg == "--platform" || arg == "-platform":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "error: missing value for --platform")
				return 2
			}
			i++
			platform = args[i]
		case strings.HasPrefix(arg, "--platform="):
			platform = strings.TrimPrefix(arg, "--platform=")
		case strings.HasPrefix(arg, "-platform="):
			platform = strings.TrimPrefix(arg, "-platform=")

		case arg == "--profile" || arg == "-profile":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "error: missing value for --profile")
				return 2
			}
			i++
			profileStr = args[i]
		case strings.HasPrefix(arg, "--profile="):
			profileStr = strings.TrimPrefix(arg, "--profile=")
		case strings.HasPrefix(arg, "-profile="):
			profileStr = strings.TrimPrefix(arg, "-profile=")

		case arg == "--db" || arg == "-db" || arg == "--db-path" || arg == "-db-path":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintf(stderr, "error: missing value for %s\n", arg)
				return 2
			}
			i++
			dbPath = args[i]
		case strings.HasPrefix(arg, "--db="):
			dbPath = strings.TrimPrefix(arg, "--db=")
		case strings.HasPrefix(arg, "-db="):
			dbPath = strings.TrimPrefix(arg, "-db=")
		case strings.HasPrefix(arg, "--db-path="):
			dbPath = strings.TrimPrefix(arg, "--db-path=")
		case strings.HasPrefix(arg, "-db-path="):
			dbPath = strings.TrimPrefix(arg, "-db-path=")

		case arg == "--kek-file" || arg == "-kek-file":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "error: missing value for --kek-file")
				return 2
			}
			i++
			kekFile = args[i]
		case strings.HasPrefix(arg, "--kek-file="):
			kekFile = strings.TrimPrefix(arg, "--kek-file=")
		case strings.HasPrefix(arg, "-kek-file="):
			kekFile = strings.TrimPrefix(arg, "-kek-file=")

		case arg == "--token-stdin" || arg == "-token-stdin":
			tokenStdin = true

		case arg == "--token-env" || arg == "-token-env":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "error: missing value for --token-env")
				return 2
			}
			i++
			tokenEnv = args[i]
		case strings.HasPrefix(arg, "--token-env="):
			tokenEnv = strings.TrimPrefix(arg, "--token-env=")
		case strings.HasPrefix(arg, "-token-env="):
			tokenEnv = strings.TrimPrefix(arg, "-token-env=")

		case arg == "--base-url" || arg == "-base-url":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "error: missing value for --base-url")
				return 2
			}
			i++
			baseURL = args[i]
		case strings.HasPrefix(arg, "--base-url="):
			baseURL = strings.TrimPrefix(arg, "--base-url=")
		case strings.HasPrefix(arg, "-base-url="):
			baseURL = strings.TrimPrefix(arg, "-base-url=")

		case arg == "--label" || arg == "-label" || arg == "--account-label" || arg == "-account-label":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "error: missing value for --label")
				return 2
			}
			i++
			label = args[i]
		case strings.HasPrefix(arg, "--label="):
			label = strings.TrimPrefix(arg, "--label=")
		case strings.HasPrefix(arg, "-label="):
			label = strings.TrimPrefix(arg, "-label=")
		case strings.HasPrefix(arg, "--account-label="):
			label = strings.TrimPrefix(arg, "--account-label=")
		case strings.HasPrefix(arg, "-account-label="):
			label = strings.TrimPrefix(arg, "-account-label=")

		case arg == "--principal" || arg == "-principal":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "error: missing value for --principal")
				return 2
			}
			i++
			principal = args[i]
		case strings.HasPrefix(arg, "--principal="):
			principal = strings.TrimPrefix(arg, "--principal=")
		case strings.HasPrefix(arg, "-principal="):
			principal = strings.TrimPrefix(arg, "-principal=")

		case arg == "--skip-verify" || arg == "-skip-verify":
			skipVerify = true

		default:
			// Never echo unknown positional arguments because users may accidentally pass a raw token.
			if strings.HasPrefix(arg, "-") {
				_, _ = fmt.Fprintf(stderr, "error: unknown flag %q for accounts import\n", strings.SplitN(arg, "=", 2)[0])
			} else {
				_, _ = fmt.Fprintln(stderr, "error: positional arguments are not allowed; pipe the token via --token-stdin or set --token-env=VAR")
			}
			return 2
		}
	}

	if platform == accounts.PlatformInstagram {
		return runAccountsImportInstagram(ctx, profileStr, dbPath, kekFile, baseURL, principal, env, stdin, stdout, stderr)
	}

	if platform != accounts.PlatformThreads {
		_, _ = fmt.Fprintf(stderr, "error: unsupported platform %q (expected %q or %q)\n", platform, accounts.PlatformThreads, accounts.PlatformInstagram)
		return 2
	}
	if isImportToken && !tokenStdin && tokenEnv == "" {
		tokenStdin = true
	}
	if tokenStdin && tokenEnv != "" {
		_, _ = fmt.Fprintln(stderr, "error: specify only one of --token-stdin or --token-env=VAR")
		return 2
	}
	if !tokenStdin && tokenEnv == "" {
		_, _ = fmt.Fprintln(stderr, "error: token input required; pass --token-stdin or --token-env=VAR (never pass tokens in argv)")
		return 2
	}

	var rawToken string
	if tokenStdin {
		if stdin == nil {
			_, _ = fmt.Fprintln(stderr, "error: stdin is empty; pipe token on stdin")
			return 2
		}
		reader := bufio.NewReader(stdin)
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			_, _ = fmt.Fprintf(stderr, "error: read token from stdin: %v\n", err)
			return 1
		}
		rawToken = strings.TrimSpace(line)
	} else {
		rawToken = strings.TrimSpace(env[tokenEnv])
	}

	if rawToken == "" {
		_, _ = fmt.Fprintln(stderr, "error: token is empty")
		return 2
	}

	reg := obs.NewSecretRegistry()
	reg.Register(rawToken)

	kekProvider, err := resolveKEKProvider(kekFile, secrets.EnvKEKVar, env, true)
	if err != nil {
		writeKEKError(stderr, "accounts import", err)
		return 2
	}
	if err := validateKEKProvider(ctx, kekProvider); err != nil {
		writeKEKError(stderr, "accounts import", err)
		return 2
	}

	db, err := openAndMigrateCLIDB(ctx, dbPath, env)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: open db: %s\n", reg.RedactString(err.Error()))
		return 1
	}
	defer func() { _ = db.Close() }()

	clk := clock.Real{}
	envelope := secrets.NewEnvelope(kekProvider)
	tokenStore := accounts.NewTokenStore(db, envelope, clk, reg)
	registry := accounts.NewRegistry(db, tokenStore, clk, nil)

	var acct accounts.Account
	if skipVerify {
		now := clk.Now().UTC()
		handle := strings.TrimSpace(label)
		if handle == "" {
			handle = "imported"
		}
		metaUserID := "imported:" + handle
		upserted, err := registry.UpsertAccount(ctx, accounts.UpsertAccountParams{
			PrincipalID:    principal,
			Platform:       platform,
			MetaUserID:     metaUserID,
			Handle:         handle,
			AuthProfile:    accounts.AuthProfileThreadsOAuth,
			Status:         accounts.StatusActive,
			GrantExpiresAt: now.Add(accounts.DefaultGrantDuration),
		})
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: upsert account: %s\n", reg.RedactString(err.Error()))
			return 1
		}
		scopes := []string{accounts.ScopeThreadsBasic}
		expiresAt := now.Add(accounts.DefaultLongLivedDuration)
		if err := tokenStore.Put(ctx, accounts.Token{
			AccountID:   upserted.ID,
			Kind:        accounts.TokenKindLongLived,
			Value:       rawToken,
			ExpiresAt:   expiresAt,
			RefreshedAt: now,
			Scopes:      scopes,
			Source:      accounts.TokenSourceImported,
		}); err != nil {
			_, _ = fmt.Fprintf(stderr, "error: store token: %s\n", reg.RedactString(err.Error()))
			return 1
		}
		upserted.TokenExpiresAt = expiresAt
		upserted.TokenSource = accounts.TokenSourceImported
		upserted.Scopes = scopes
		upserted.MissingScopes = []string{}
		upserted.Warnings = accounts.AccountWarnings(upserted, now)
		acct = upserted
	} else {
		if baseURL == "" {
			baseURL = strings.TrimSpace(env["THREADS_INSTAGRAM_MCP_META_BASE_URL"])
		}
		gClient := &graph.Client{
			Doer:    &http.Client{Timeout: 30 * time.Second},
			BaseURL: baseURL,
			Clock:   clk,
		}
		api := threads.New(gClient)
		importer := accounts.NewImporter(registry, tokenStore, api, clk, accounts.ImportConfig{})
		res, err := importer.ImportToken(ctx, principal, platform, rawToken, label)
		if err != nil {
			return writeCLIAppError(stderr, reg, "import token", err)
		}
		acct = res.Account
	}

	auditLog := audit.NewLog(db, audit.WithClock(clk), audit.WithRegistry(reg))
	if _, err := auditLog.Append(ctx, audit.Entry{
		PrincipalID: acct.PrincipalID,
		Actor:       "cli",
		Action:      audit.ActAccountConnect,
		Target:      acct.ID,
		Detail: map[string]any{
			"platform": acct.Platform,
			"handle":   acct.Handle,
			"source":   accounts.TokenSourceImported,
			"scopes":   acct.Scopes,
		},
	}); err != nil {
		_, _ = fmt.Fprintf(stderr, "error: audit log append: %s\n", reg.RedactString(err.Error()))
		return 1
	}

	b, err := json.MarshalIndent(acct, "", "  ")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: marshal account summary: %s\n", reg.RedactString(err.Error()))
		return 1
	}
	_, _ = fmt.Fprintln(stdout, string(b))
	return 0
}

func runAccountsImportInstagram(
	ctx context.Context,
	profileStr, dbPath, kekFile, baseURL, principal string,
	env map[string]string,
	stdin io.Reader,
	stdout, stderr io.Writer,
) int {
	profile := domain.AuthProfile(strings.TrimSpace(profileStr))
	if profile == "" {
		profile = domain.AuthUnified
	}
	if profile != domain.AuthUnified {
		_, _ = fmt.Fprintf(stderr, "error: invalid_argument: accounts import-token for instagram supports --profile=unified (got %q)\n", profileStr)
		return 2
	}
	if stdin == nil {
		_, _ = fmt.Fprintln(stderr, "error: stdin is empty; pipe SUAT token on stdin")
		return 2
	}
	reader := bufio.NewReader(stdin)
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		_, _ = fmt.Fprintf(stderr, "error: read token from stdin: %v\n", err)
		return 1
	}
	rawToken := strings.TrimSpace(line)
	if rawToken == "" {
		_, _ = fmt.Fprintln(stderr, "error: token is empty")
		return 2
	}

	reg := obs.NewSecretRegistry()
	reg.Register(rawToken)

	kekProvider, err := resolveKEKProvider(kekFile, secrets.EnvKEKVar, env, true)
	if err != nil {
		writeKEKError(stderr, "accounts import-token", err)
		return 2
	}
	if err := validateKEKProvider(ctx, kekProvider); err != nil {
		writeKEKError(stderr, "accounts import-token", err)
		return 2
	}

	db, err := openAndMigrateCLIDB(ctx, dbPath, env)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: open db: %s\n", reg.RedactString(err.Error()))
		return 1
	}
	defer func() { _ = db.Close() }()

	if baseURL == "" {
		baseURL = strings.TrimSpace(env["THREADS_INSTAGRAM_MCP_META_BASE_URL"])
	}

	clk := clock.Real{}
	envelope := secrets.NewEnvelope(kekProvider)
	tokenStore := accounts.NewTokenStore(db, envelope, clk, reg)
	auditLog := audit.NewLog(db, audit.WithClock(clk), audit.WithRegistry(reg))
	registry := accounts.NewRegistry(
		db,
		tokenStore,
		clk,
		nil,
		accounts.WithIGBaseURL(baseURL),
		accounts.WithAuditLog(auditLog),
	)

	refs, err := registry.ConnectInstagram(ctx, profile, accounts.Credential{
		PrincipalID: principal,
		AccessToken: rawToken,
	})
	if err != nil {
		return writeCLIAppError(stderr, reg, "import-token instagram", err)
	}

	outAccts := make([]accounts.Account, 0, len(refs))
	for _, ref := range refs {
		acct, err := registry.Get(ctx, principal, ref.ID)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: load account: %s\n", reg.RedactString(err.Error()))
			return 1
		}
		if _, err := auditLog.Append(ctx, audit.Entry{
			PrincipalID: acct.PrincipalID,
			Actor:       "cli",
			Action:      audit.ActAccountConnect,
			Target:      acct.ID,
			Detail: map[string]any{
				"platform":     acct.Platform,
				"auth_profile": acct.AuthProfile,
				"handle":       acct.Handle,
				"source":       accounts.TokenSourceImported,
				"scopes":       acct.Scopes,
			},
		}); err != nil {
			_, _ = fmt.Fprintf(stderr, "error: audit log append: %s\n", reg.RedactString(err.Error()))
			return 1
		}
		outAccts = append(outAccts, acct)
	}

	var payload any = outAccts
	if len(outAccts) == 1 {
		payload = outAccts[0]
	}
	b, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: marshal account summary: %s\n", reg.RedactString(err.Error()))
		return 1
	}
	_, _ = fmt.Fprintln(stdout, reg.RedactString(string(b)))
	return 0
}

func writeCLIAppError(stderr io.Writer, reg *obs.SecretRegistry, op string, err error) int {
	var appErr *errs.Error
	if errors.As(err, &appErr) {
		msg := reg.RedactString(appErr.Error())
		hint := reg.RedactString(appErr.Hint)
		if hint != "" {
			_, _ = fmt.Fprintf(stderr, "error: %s: %s (%s)\n", appErr.Code, msg, hint)
		} else {
			_, _ = fmt.Fprintf(stderr, "error: %s: %s\n", appErr.Code, msg)
		}
		if appErr.Code == errs.CodeInvalidArgument || appErr.Code == errs.CodeKEKUnavailable {
			return 2
		}
		return 1
	}
	_, _ = fmt.Fprintf(stderr, "error: %s: %s\n", op, reg.RedactString(err.Error()))
	return 1
}

func runAccountsList(ctx context.Context, args []string, env map[string]string, stdout, stderr io.Writer) int {
	var (
		dbPath    string
		principal = "local"
	)

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if isHelpFlag(arg) {
			writeAccountsHelp(stdout)
			return 0
		}
		switch {
		case arg == "--db" || arg == "-db" || arg == "--db-path" || arg == "-db-path":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintf(stderr, "error: missing value for %s\n", arg)
				return 2
			}
			i++
			dbPath = args[i]
		case strings.HasPrefix(arg, "--db="):
			dbPath = strings.TrimPrefix(arg, "--db=")
		case strings.HasPrefix(arg, "-db="):
			dbPath = strings.TrimPrefix(arg, "-db=")
		case strings.HasPrefix(arg, "--db-path="):
			dbPath = strings.TrimPrefix(arg, "--db-path=")
		case strings.HasPrefix(arg, "-db-path="):
			dbPath = strings.TrimPrefix(arg, "-db-path=")

		case arg == "--principal" || arg == "-principal":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "error: missing value for --principal")
				return 2
			}
			i++
			principal = args[i]
		case strings.HasPrefix(arg, "--principal="):
			principal = strings.TrimPrefix(arg, "--principal=")
		case strings.HasPrefix(arg, "-principal="):
			principal = strings.TrimPrefix(arg, "-principal=")

		default:
			_, _ = fmt.Fprintf(stderr, "error: unknown flag or argument %q for accounts list\n", arg)
			return 2
		}
	}

	db, err := openAndMigrateCLIDB(ctx, dbPath, env)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: open db: %v\n", err)
		return 1
	}
	defer func() { _ = db.Close() }()

	registry := accounts.NewRegistry(db, nil, clock.Real{}, nil)
	list, err := registry.List(ctx, principal)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: list accounts: %v\n", err)
		return 1
	}
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: marshal accounts: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintln(stdout, string(b))
	return 0
}
