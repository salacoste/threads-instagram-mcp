package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/transport"
	"github.com/salacoste/threads-instagram-mcp/internal/webui"
)

// WriteStudioHelp prints CLI usage for `threads-instagram-mcp studio`.
func WriteStudioHelp(w io.Writer) {
	_, _ = fmt.Fprintln(w, "usage: threads-instagram-mcp studio open [--host=127.0.0.1] [--port=8765] [--no-open] [--db=URL] [--db-path=PATH] [--kek-file=PATH] [--help|-h]")
}

// RunStudio dispatches `threads-instagram-mcp studio <subcommand>`.
func RunStudio(ctx context.Context, args []string, env map[string]string, stdout, stderr io.Writer) int {
	if len(args) > 0 && isHelpFlag(args[0]) {
		WriteStudioHelp(stdout)
		return 0
	}
	if len(args) == 0 || args[0] != "open" {
		WriteStudioHelp(stderr)
		return 2
	}
	return RunStudioOpen(ctx, args[1:], env, stdout, stderr)
}

// RunStudioOpen mints a 60-second single-use loopback bootstrap code against the local
// Web Studio daemon (or stores it in the vault for exchange) and prints the clean Studio URL
// without ever placing the raw daemon bearer token in a URL or browser history.
func RunStudioOpen(ctx context.Context, args []string, env map[string]string, stdout, stderr io.Writer) int {
	var (
		host    = "127.0.0.1"
		port    = transport.DefaultDaemonPort
		noOpen  bool
		mode    string
		dbPath  string
		kekFile string
	)

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if isHelpFlag(arg) {
			WriteStudioHelp(stdout)
			return 0
		}
		switch {
		case arg == "--no-open" || arg == "-no-open":
			noOpen = true
		case strings.HasPrefix(arg, "--no-open="):
			b, ok := parseSimpleBool(strings.TrimPrefix(arg, "--no-open="))
			if !ok {
				_, _ = fmt.Fprintf(stderr, "error: invalid boolean for --no-open: %q\n", arg)
				return 2
			}
			noOpen = b
		case arg == "--host" || arg == "-host":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "error: missing value for --host")
				return 2
			}
			i++
			host = args[i]
		case strings.HasPrefix(arg, "--host="):
			host = strings.TrimPrefix(arg, "--host=")
		case arg == "--port" || arg == "-port":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "error: missing value for --port")
				return 2
			}
			i++
			p, err := strconv.Atoi(args[i])
			if err != nil || p < 1 || p > 65535 {
				_, _ = fmt.Fprintf(stderr, "error: invalid --port %q\n", args[i])
				return 2
			}
			port = p
		case strings.HasPrefix(arg, "--port="):
			raw := strings.TrimPrefix(arg, "--port=")
			p, err := strconv.Atoi(raw)
			if err != nil || p < 1 || p > 65535 {
				_, _ = fmt.Fprintf(stderr, "error: invalid --port %q\n", raw)
				return 2
			}
			port = p
		case arg == "--mode" || arg == "-mode":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "error: missing value for --mode")
				return 2
			}
			i++
			mode = args[i]
		case strings.HasPrefix(arg, "--mode="):
			mode = strings.TrimPrefix(arg, "--mode=")
		case arg == "--db" || arg == "-db" || arg == "--db-path" || arg == "-db-path":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintf(stderr, "error: missing value for %s\n", arg)
				return 2
			}
			i++
			dbPath = args[i]
		case strings.HasPrefix(arg, "--db="):
			dbPath = strings.TrimPrefix(arg, "--db=")
		case strings.HasPrefix(arg, "--db-path="):
			dbPath = strings.TrimPrefix(arg, "--db-path=")
		case arg == "--kek-file" || arg == "-kek-file":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "error: missing value for --kek-file")
				return 2
			}
			i++
			kekFile = args[i]
		case strings.HasPrefix(arg, "--kek-file="):
			kekFile = strings.TrimPrefix(arg, "--kek-file=")
		default:
			_, _ = fmt.Fprintf(stderr, "error: unknown flag %q for studio open\n", arg)
			return 2
		}
	}

	if err := webui.ValidateMode(mode, true); err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}

	bindAddr := net.JoinHostPort(host, strconv.Itoa(port))
	if err := transport.ValidateDaemonBind(bindAddr); err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}

	studioBase := "http://" + bindAddr
	studioURL := studioBase + "/studio"
	if probeStudioDemoMode(ctx, studioBase) {
		_, _ = fmt.Fprintf(stdout, "Web Studio Demo URL: %s\n", studioURL)
		_, _ = fmt.Fprintln(stdout, "Demo mode active: zero credentials required (local synthetic fixtures).")
		if !noOpen {
			_ = launchStudioBrowser(ctx, studioURL)
		}
		return 0
	}

	kek, err := resolveKEKProvider(kekFile, secrets.EnvKEKVar, env, true)
	if err != nil {
		writeKEKError(stderr, "KEK", err)
		return 2
	}
	if err := validateKEKProvider(ctx, kek); err != nil {
		writeKEKError(stderr, "KEK", err)
		return 2
	}

	db, err := openAndMigrateCLIDB(ctx, dbPath, env)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: open db: %v\n", err)
		return 1
	}
	defer func() { _ = db.Close() }()

	vault := secrets.NewVault(db, secrets.NewEnvelope(kek), clock.Real{})
	daemonTok, err := transport.LoadOrCreateDaemonToken(ctx, vault, obs.DefaultRegistry())
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: load daemon token: %v\n", err)
		return 1
	}

	code, expiresAt, err := requestStudioBootstrapCode(ctx, studioBase, daemonTok)
	if err != nil {
		// Fall back to minting a vault-backed 60s code when the daemon isn't queried over HTTP yet.
		authStore := webui.NewDaemonAuthStore(clock.Real{}, obs.DefaultRegistry(), vault)
		code, expiresAt, err = authStore.MintBootstrapCode(ctx)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: mint studio bootstrap code: %v\n", err)
			return 1
		}
	}

	_, _ = fmt.Fprintf(stdout, "Web Studio URL: %s\n", studioURL)
	_, _ = fmt.Fprintf(stdout, "One-time bootstrap code (expires %s, single-use 60s): %s\n", expiresAt.UTC().Format(time.RFC3339), code)

	if !noOpen {
		_ = launchStudioBrowser(ctx, studioURL)
	}
	return 0
}

func probeStudioDemoMode(ctx context.Context, studioBase string) bool {
	probeCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, studioBase+"/studio/auth/mode", nil)
	if err != nil {
		return false
	}
	req.Header.Set("Accept", "application/json")
	client := &http.Client{Timeout: 1500 * time.Millisecond}
	resp, err := client.Do(req) // #nosec G704 -- validated loopback-only daemon address
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var out struct {
		DemoMode bool `json:"demo_mode"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return false
	}
	return out.DemoMode
}

func requestStudioBootstrapCode(ctx context.Context, studioBase, daemonBearer string) (string, time.Time, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, studioBase+"/studio/auth/bootstrap", nil)
	if err != nil {
		return "", time.Time{}, err
	}
	req.Header.Set("Authorization", "Bearer "+daemonBearer)
	req.Header.Set("Accept", "application/json")

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req) // #nosec G704 -- validated loopback-only daemon address
	if err != nil {
		return "", time.Time{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", time.Time{}, fmt.Errorf("studio bootstrap returned HTTP %d", resp.StatusCode)
	}
	var out struct {
		Code      string `json:"code"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", time.Time{}, err
	}
	if strings.TrimSpace(out.Code) == "" {
		return "", time.Time{}, fmt.Errorf("studio bootstrap returned empty code")
	}
	exp, err := time.Parse(time.RFC3339, out.ExpiresAt)
	if err != nil {
		exp = time.Now().UTC().Add(webui.DefaultBootstrapCodeTTL)
	}
	return out.Code, exp.UTC(), nil
}

func launchStudioBrowser(ctx context.Context, studioURL string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.CommandContext(ctx, "open", studioURL).Start() // #nosec G204 -- studioURL is validated loopback http://<host>:<port>/studio
	case "linux":
		return exec.CommandContext(ctx, "xdg-open", studioURL).Start() // #nosec G204 -- studioURL is validated loopback http://<host>:<port>/studio
	default:
		return nil
	}
}
