// Package app is the composition root: subcommands, wiring, lifecycle (STORY-01-09).
package app

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/analytics"
	"github.com/salacoste/threads-instagram-mcp/internal/analytics/pdf"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/authserver"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/config"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/crm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/drafts"
	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
	"github.com/salacoste/threads-instagram-mcp/internal/intel"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/mcpserver"
	"github.com/salacoste/threads-instagram-mcp/internal/media/transcode"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/graph"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/oembed"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
	"github.com/salacoste/threads-instagram-mcp/internal/transport"
	"github.com/salacoste/threads-instagram-mcp/internal/webhook"
	"github.com/salacoste/threads-instagram-mcp/internal/webui"
)

const (
	defaultVersion    = "v0.0.0-dev"
	defaultCommit     = "unknown"
	defaultRemotePort = 8080
)

// BuildInfo is set by the main package from -ldflags -X values.
type BuildInfo struct {
	Version string
	Commit  string
}

// Run executes one command line (args exclude the program name) and returns the process exit code:
// 0 ok, 2 usage or config error, 1 runtime failure. It never writes to the real os.Stdout/os.Stderr;
// stdout is only the MCP stdio stream or the output of --version, config show, and CLI subcommands.
func Run(ctx context.Context, info BuildInfo, args []string, env map[string]string, stdin io.Reader, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	ver := info.Version
	if ver == "" {
		ver = defaultVersion
	}
	com := info.Commit
	if com == "" {
		com = defaultCommit
	}

	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, "usage: threads-instagram-mcp <serve|studio|install|call|config show|keys|accounts|audit|breaker|daemon|doctor|intel|--version>")
		return 2
	}

	switch args[0] {
	case "--help", "-help", "-h", "help":
		if args[0] == "help" && len(args) > 1 {
			switch args[1] {
			case "serve":
				writeServeHelp(stdout)
				return 0
			case "studio":
				WriteStudioHelp(stdout)
				return 0
			case "install":
				writeInstallHelp(stdout)
				return 0
			case "call":
				writeCallHelp(stdout)
				return 0
			case "config":
				writeConfigHelp(stdout)
				return 0
			case "keys":
				writeKeysHelp(stdout)
				return 0
			case "accounts":
				writeAccountsHelp(stdout)
				return 0
			case "audit":
				writeAuditVerifyHelp(stdout)
				return 0
			case "breaker":
				writeBreakerResetHelp(stdout)
				return 0
			case "daemon":
				writeDaemonHelp(stdout)
				return 0
			case "doctor":
				writeDoctorHelp(stdout)
				return 0
			case "intel":
				writeIntelCLIHelp(stdout)
				return 0
			}
		}
		writeRootHelp(stdout)
		return 0

	case "--version", "-version":
		_, _ = fmt.Fprintf(stdout, "threads-instagram-mcp %s commit %s mcp-eras %s,%s\n", ver, com, mcpserver.EraModern, mcpserver.EraLegacy)
		return 0

	case "config":
		return runConfig(args[1:], env, stdout, stderr)

	case "serve":
		return runServe(ctx, ver, com, args[1:], env, stdin, stdout, stderr)

	case "studio":
		return RunStudio(ctx, args[1:], env, stdout, stderr)

	case "install":
		return runInstall(ctx, args[1:], stdout, stderr)

	case "call":
		return runCallWithEnv(ctx, args[1:], env, stdin, stdout, stderr)

	case "keys":
		return runKeys(ctx, args[1:], env, stdout, stderr)

	case "accounts":
		return runAccounts(ctx, args[1:], env, stdin, stdout, stderr)

	case "audit":
		return runAudit(ctx, args[1:], env, stdout, stderr)

	case "breaker":
		return runBreaker(ctx, args[1:], env, stdout, stderr)

	case "daemon":
		return runDaemon(ctx, args[1:], env, stdout, stderr)

	case "doctor":
		return runDoctor(ctx, args[1:], env, stdout, stderr)

	case "intel":
		return RunIntelCLI(ctx, args[1:], env, stdin, stdout, stderr)

	default:
		_, _ = fmt.Fprintf(stderr, "unknown command %q; use one of: serve, studio, install, call, config show, keys, accounts, audit, breaker, daemon, doctor, intel, --version, --help\n", args[0])
		return 2
	}
}

func writeRootHelp(w io.Writer) {
	_, _ = fmt.Fprintln(w, "usage: threads-instagram-mcp <command> [flags]")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Commands:")
	_, _ = fmt.Fprintln(w, "  serve            Start the MCP server (local stdio, daemon HTTP, or remote HTTPS)")
	_, _ = fmt.Fprintln(w, "  studio open      Mint a single-use loopback bootstrap code and open the embedded Web Studio")
	_, _ = fmt.Fprintln(w, "  install          Configure a local MCP client (claude-desktop, claude-code, cursor, vscode, codex)")
	_, _ = fmt.Fprintln(w, "  call             Invoke an MCP tool directly from the terminal")
	_, _ = fmt.Fprintln(w, "  config show      Print effective configuration")
	_, _ = fmt.Fprintln(w, "  keys rotate      Rotate the Key Encryption Key (KEK)")
	_, _ = fmt.Fprintln(w, "  accounts import  Import a long-lived Meta Threads token")
	_, _ = fmt.Fprintln(w, "  accounts list    List connected accounts")
	_, _ = fmt.Fprintln(w, "  audit verify     Verify the tamper-evident audit hash chain")
	_, _ = fmt.Fprintln(w, "  breaker reset    Reset a tripped per-account write circuit breaker")
	_, _ = fmt.Fprintln(w, "  daemon token     Print or rotate the local-daemon bearer token")
	_, _ = fmt.Fprintln(w, "  doctor           Run diagnostic checks")
	_, _ = fmt.Fprintln(w, "  intel            Configure Meta Ad Library (--token-stdin|--token-env) & BYOK enrichment (--key-stdin|--key-env)")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Global / Config Flags:")
	_, _ = fmt.Fprintln(w, "  --mode=local|daemon|remote   Server mode (default: local)")
	_, _ = fmt.Fprintln(w, "  --log-level=debug|info|warn|error")
	_, _ = fmt.Fprintln(w, "  --tools=PROFILE              High-level tool profile (threads|instagram|read|creator|all)")
	_, _ = fmt.Fprintln(w, "  --toolsets=LIST              Comma-separated enabled toolsets")
	_, _ = fmt.Fprintln(w, "  --readonly                   Disable all write and destructive tools")
	_, _ = fmt.Fprintln(w, "  --dry-run                    Force all write and destructive tools into non-mutating DRY_RUN mode")
	_, _ = fmt.Fprintln(w, "  --disabled-actions=LIST      Comma-separated tool names blocked by policy")
	_, _ = fmt.Fprintln(w, "  --precreate-lead-minutes=N   Lead time in minutes before schedule_at for IG container pre-creation (1..60)")
	_, _ = fmt.Fprintln(w, "  --enable-ig-dm               Enable Instagram Direct Messaging tools (ig.dm)")
	_, _ = fmt.Fprintln(w, "  --ig-dm-human-agent          Allow HUMAN_AGENT tag for 7-day Instagram DM window")
	_, _ = fmt.Fprintln(w, "  --enable-ig-autodm           Enable opt-in Instagram Comment-to-DM automation (requires --enable-ig-dm)")
	_, _ = fmt.Fprintln(w, "  --remote-stateless-dcr       Enable stateless HMAC Dynamic Client Registration in remote mode")
	_, _ = fmt.Fprintln(w, "  --enable-mcp-ui              Enable experimental sandboxed ui:// preview resources")
	_, _ = fmt.Fprintln(w, "  --enable-web-ui              Enable opt-in embedded Web Studio (daemon or remote mode only)")
	_, _ = fmt.Fprintln(w, "  --demo                       Run Web Studio with zero-credential in-memory fixtures (forbidden in remote mode)")
	_, _ = fmt.Fprintln(w, "  --ffmpeg-path=PATH           Optional ffmpeg binary path (or 'disabled' for pure-Go fallback)")
	_, _ = fmt.Fprintln(w, "  --ffprobe-path=PATH          Optional ffprobe binary path")
	_, _ = fmt.Fprintln(w, "  --ffmpeg-hwaccel=none|auto   Optional hardware H.264 encoder mode with libx264 fallback (default: none)")
	_, _ = fmt.Fprintln(w, "  --media-kit-dir=PATH         Confined local export directory for PDF Media Kits and prepared media")
	_, _ = fmt.Fprintln(w, "  --pdf-renderer=fpdf|typst    PDF Media Kit renderer (default: fpdf; typst forbidden in remote mode)")
	_, _ = fmt.Fprintln(w, "  --typst-path=PATH            Optional explicit path to typst binary for --pdf-renderer=typst")
	_, _ = fmt.Fprintln(w, "  --enable-intel-byok          Enable opt-in BYOK external enrichment adapter (requires --intel-byok-ack)")
	_, _ = fmt.Fprintln(w, "  --intel-byok-ack             Acknowledge commercial licensing & compliance for BYOK enrichment")
	_, _ = fmt.Fprintln(w, "  --enrichment-provider-url=URL          External BYOK enrichment /v1 provider base URL")
	_, _ = fmt.Fprintln(w, "  --enrichment-provider-allow-hosts=LIST Comma-separated host allowlist for BYOK enrichment provider")
	_, _ = fmt.Fprintln(w, "  --enrichment-provider-allow-loopback   Allow local loopback BYOK sidecars (forbidden in remote mode)")
	_, _ = fmt.Fprintln(w, "  --analytics-snapshot-interval-hours=N  Periodic analytics snapshot interval in hours (0=manual, 1..168)")
	_, _ = fmt.Fprintln(w, "  --public-url=URL             Public HTTPS base URL (required in remote mode)")
	_, _ = fmt.Fprintln(w, "  --db=URL                     Database URL (sqlite:///path or postgres://host/db)")
	_, _ = fmt.Fprintln(w, "  --db-path=PATH               SQLite database path (alias for --db)")
	_, _ = fmt.Fprintln(w, "  --config=PATH                YAML config file path")
	_, _ = fmt.Fprintln(w, "  --version                    Print version and commit information")
	_, _ = fmt.Fprintln(w, "  --help, -h                   Show help")
}

func writeConfigHelp(w io.Writer) {
	_, _ = fmt.Fprintln(w, "usage: threads-instagram-mcp config show [--format=json] [--mode=local|daemon|remote] [--log-level=debug|info|warn|error] [--tools=PROFILE] [--toolsets=LIST] [--readonly] [--dry-run] [--demo] [--disabled-actions=LIST] [--precreate-lead-minutes=N] [--enable-ig-dm] [--ig-dm-human-agent] [--enable-ig-autodm] [--remote-stateless-dcr] [--enable-mcp-ui] [--enable-web-ui] [--ffmpeg-path=PATH] [--ffprobe-path=PATH] [--ffmpeg-hwaccel=none|auto] [--media-kit-dir=PATH] [--pdf-renderer=fpdf|typst] [--typst-path=PATH] [--enable-intel-byok] [--intel-byok-ack] [--enrichment-provider-url=URL] [--enrichment-provider-allow-hosts=LIST] [--enrichment-provider-allow-loopback] [--analytics-snapshot-interval-hours=N] [--public-url=URL] [--db=URL] [--db-path=PATH] [--config=PATH] [--help|-h]")
}

func writeServeHelp(w io.Writer) {
	_, _ = fmt.Fprintln(w, "usage: threads-instagram-mcp serve [flags]")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Config Flags:")
	_, _ = fmt.Fprintln(w, "  --mode=local|daemon|remote   Server mode (default: local)")
	_, _ = fmt.Fprintln(w, "  --log-level=debug|info|warn|error")
	_, _ = fmt.Fprintln(w, "  --tools=PROFILE              High-level tool profile (threads|instagram|read|creator|all)")
	_, _ = fmt.Fprintln(w, "  --toolsets=LIST              Comma-separated enabled toolsets")
	_, _ = fmt.Fprintln(w, "  --readonly                   Disable all write and destructive tools")
	_, _ = fmt.Fprintln(w, "  --dry-run                    Force all write and destructive tools into non-mutating DRY_RUN mode")
	_, _ = fmt.Fprintln(w, "  --disabled-actions=LIST      Comma-separated tool names blocked by policy")
	_, _ = fmt.Fprintln(w, "  --precreate-lead-minutes=N   Lead time in minutes before schedule_at for IG container pre-creation (1..60)")
	_, _ = fmt.Fprintln(w, "  --enable-ig-dm               Enable Instagram Direct Messaging tools (ig.dm)")
	_, _ = fmt.Fprintln(w, "  --ig-dm-human-agent          Allow HUMAN_AGENT tag for 7-day Instagram DM window")
	_, _ = fmt.Fprintln(w, "  --enable-ig-autodm           Enable opt-in Instagram Comment-to-DM automation (requires --enable-ig-dm)")
	_, _ = fmt.Fprintln(w, "  --remote-stateless-dcr       Enable stateless HMAC Dynamic Client Registration in remote mode")
	_, _ = fmt.Fprintln(w, "  --enable-mcp-ui              Enable experimental sandboxed ui:// preview resources")
	_, _ = fmt.Fprintln(w, "  --enable-web-ui              Enable opt-in embedded Web Studio (daemon or remote mode only)")
	_, _ = fmt.Fprintln(w, "  --demo                       Run Web Studio with zero-credential in-memory fixtures (forbidden in remote mode)")
	_, _ = fmt.Fprintln(w, "  --ffmpeg-path=PATH           Optional ffmpeg binary path (or 'disabled' for pure-Go fallback)")
	_, _ = fmt.Fprintln(w, "  --ffprobe-path=PATH          Optional ffprobe binary path")
	_, _ = fmt.Fprintln(w, "  --ffmpeg-hwaccel=none|auto   Optional hardware H.264 encoder mode with libx264 fallback (default: none)")
	_, _ = fmt.Fprintln(w, "  --media-kit-dir=PATH         Confined local export directory for PDF Media Kits and prepared media")
	_, _ = fmt.Fprintln(w, "  --pdf-renderer=fpdf|typst    PDF Media Kit renderer (default: fpdf; typst forbidden in remote mode)")
	_, _ = fmt.Fprintln(w, "  --typst-path=PATH            Optional explicit path to typst binary for --pdf-renderer=typst")
	_, _ = fmt.Fprintln(w, "  --enable-intel-byok          Enable opt-in BYOK external enrichment adapter (requires --intel-byok-ack)")
	_, _ = fmt.Fprintln(w, "  --intel-byok-ack             Acknowledge commercial licensing & compliance for BYOK enrichment")
	_, _ = fmt.Fprintln(w, "  --enrichment-provider-url=URL          External BYOK enrichment /v1 provider base URL")
	_, _ = fmt.Fprintln(w, "  --enrichment-provider-allow-hosts=LIST Comma-separated host allowlist for BYOK enrichment provider")
	_, _ = fmt.Fprintln(w, "  --enrichment-provider-allow-loopback   Allow local loopback BYOK sidecars (forbidden in remote mode)")
	_, _ = fmt.Fprintln(w, "  --analytics-snapshot-interval-hours=N  Periodic analytics snapshot interval in hours (0=manual, 1..168)")
	_, _ = fmt.Fprintln(w, "  --public-url=URL             Public HTTPS base URL (required in remote mode)")
	_, _ = fmt.Fprintln(w, "  --db=URL                     Database URL (sqlite:///path or postgres://host/db)")
	_, _ = fmt.Fprintln(w, "  --db-path=PATH               SQLite database path (alias for --db)")
	_, _ = fmt.Fprintln(w, "  --config=PATH                YAML config file path")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Server Flags:")
	_, _ = fmt.Fprintln(w, "  --bind=HOST                  Listen host (default: 127.0.0.1)")
	_, _ = fmt.Fprintln(w, "  --port=PORT                  Listen port (defaults: 8765 daemon, 8080 remote)")
	_, _ = fmt.Fprintln(w, "  --kek-file=PATH              Path to 0600 KEK file (env: THREADS_INSTAGRAM_MCP_KEK_FILE)")
	_, _ = fmt.Fprintln(w, "  --metrics-token=TOKEN        Bearer token for /metrics")
	_, _ = fmt.Fprintln(w, "  --webhook-verify-token=TOKEN Verify token for Meta webhook GET challenges")
	_, _ = fmt.Fprintln(w, "  --meta-app-id=ID             Meta App ID for OAuth")
	_, _ = fmt.Fprintln(w, "  --meta-app-secret=SECRET     Meta App Secret for OAuth and webhook HMAC")
	_, _ = fmt.Fprintln(w, "  --allow-insecure-public-url  Allow http:// --public-url in remote mode (testing only)")
	_, _ = fmt.Fprintln(w, "  --confirm-tool-code          Enable opt-in local tool_code confirmation for writes")
	_, _ = fmt.Fprintln(w, "  --help, -h                   Show help")
}

func runConfig(args []string, env map[string]string, stdout, stderr io.Writer) int {
	if len(args) > 0 && isHelpFlag(args[0]) {
		writeConfigHelp(stdout)
		return 0
	}
	if len(args) == 0 || args[0] != "show" {
		_, _ = fmt.Fprintln(stderr, "usage: threads-instagram-mcp config show [--format=json] [flags...]")
		return 2
	}

	format := "json"
	cfgArgs := make([]string, 0, len(args)-1)
	rest := args[1:]
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if isHelpFlag(arg) {
			writeConfigHelp(stdout)
			return 0
		}
		if arg == "--format" || arg == "-format" {
			if i+1 >= len(rest) {
				_, _ = fmt.Fprintln(stderr, "config error: format: missing value for --format")
				return 2
			}
			i++
			format = rest[i]
			continue
		}
		if strings.HasPrefix(arg, "--format=") {
			format = strings.TrimPrefix(arg, "--format=")
			continue
		}
		if strings.HasPrefix(arg, "-format=") {
			format = strings.TrimPrefix(arg, "-format=")
			continue
		}
		cfgArgs = append(cfgArgs, arg)
	}

	if format != "json" {
		_, _ = fmt.Fprintf(stderr, "config error: format: unsupported format %q (use json)\n", format)
		return 2
	}

	cfg, err := loadConfig(cfgArgs, env)
	if err != nil {
		writeConfigError(stderr, err)
		return 2
	}

	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: marshal config: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintln(stdout, string(b))
	return 0
}

type serveFlags struct {
	bind                   string
	port                   int
	portSet                bool
	kekFile                string
	metricsToken           string
	allowInsecurePublicURL bool
	webhookVerifyToken     string
	metaAppID              string
	metaAppSecret          string
	confirmToolCode        bool
}

func parseServeFlags(args []string, env map[string]string) (serveFlags, []string, error) {
	sf := serveFlags{
		bind:               strings.TrimSpace(env[config.EnvPrefix+"BIND"]),
		kekFile:            strings.TrimSpace(env[config.EnvPrefix+"KEK_FILE"]),
		metricsToken:       strings.TrimSpace(env[config.EnvPrefix+"METRICS_TOKEN"]),
		webhookVerifyToken: strings.TrimSpace(env[config.EnvPrefix+"WEBHOOK_VERIFY_TOKEN"]),
		metaAppID:          strings.TrimSpace(env[config.EnvPrefix+"META_APP_ID"]),
		metaAppSecret:      strings.TrimSpace(env[config.EnvPrefix+"META_APP_SECRET"]),
	}
	if p := strings.TrimSpace(env[config.EnvPrefix+"PORT"]); p != "" {
		v, err := strconv.Atoi(p)
		if err != nil || v < 0 || v > 65535 {
			return sf, nil, &config.KeyError{Key: "port", Value: p, Hint: "use an integer between 0 and 65535"}
		}
		sf.port = v
		sf.portSet = true
	}
	if raw := strings.TrimSpace(env[config.EnvPrefix+"ALLOW_INSECURE_PUBLIC_URL"]); raw != "" {
		b, ok := parseSimpleBool(raw)
		if !ok {
			return sf, nil, &config.KeyError{Key: "allow_insecure_public_url", Value: raw, Hint: "use true or false"}
		}
		sf.allowInsecurePublicURL = b
	}
	if raw := strings.TrimSpace(env[config.EnvPrefix+"CONFIRM_TOOL_CODE"]); raw != "" {
		b, ok := parseSimpleBool(raw)
		if !ok {
			return sf, nil, &config.KeyError{Key: "confirm_tool_code", Value: raw, Hint: "use true or false"}
		}
		sf.confirmToolCode = b
	}

	cfgArgs := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			cfgArgs = append(cfgArgs, args[i:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			cfgArgs = append(cfgArgs, arg)
			continue
		}
		trimmed := strings.TrimPrefix(arg, "--")
		if trimmed == arg {
			trimmed = strings.TrimPrefix(arg, "-")
		}
		name, val, hasEq := strings.Cut(trimmed, "=")
		key := strings.ReplaceAll(name, "-", "_")

		readVal := func() (string, error) {
			if hasEq {
				return val, nil
			}
			if i+1 >= len(args) {
				return "", &config.KeyError{Key: key, Hint: fmt.Sprintf("missing value for --%s", name)}
			}
			i++
			return args[i], nil
		}

		switch key {
		case "bind":
			v, err := readVal()
			if err != nil {
				return sf, nil, err
			}
			sf.bind = strings.TrimSpace(v)
		case "port":
			v, err := readVal()
			if err != nil {
				return sf, nil, err
			}
			p, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil || p < 0 || p > 65535 {
				return sf, nil, &config.KeyError{Key: "port", Value: v, Hint: "use an integer between 0 and 65535"}
			}
			sf.port = p
			sf.portSet = true
		case "kek_file":
			v, err := readVal()
			if err != nil {
				return sf, nil, err
			}
			sf.kekFile = strings.TrimSpace(v)
		case "metrics_token":
			v, err := readVal()
			if err != nil {
				return sf, nil, err
			}
			sf.metricsToken = strings.TrimSpace(v)
		case "webhook_verify_token":
			v, err := readVal()
			if err != nil {
				return sf, nil, err
			}
			sf.webhookVerifyToken = strings.TrimSpace(v)
		case "meta_app_id":
			v, err := readVal()
			if err != nil {
				return sf, nil, err
			}
			sf.metaAppID = strings.TrimSpace(v)
		case "meta_app_secret":
			v, err := readVal()
			if err != nil {
				return sf, nil, err
			}
			sf.metaAppSecret = strings.TrimSpace(v)
		case "allow_insecure_public_url":
			if !hasEq {
				sf.allowInsecurePublicURL = true
			} else {
				b, ok := parseSimpleBool(val)
				if !ok {
					return sf, nil, &config.KeyError{Key: "allow_insecure_public_url", Value: val, Hint: "use true or false"}
				}
				sf.allowInsecurePublicURL = b
			}
		case "confirm_tool_code":
			if !hasEq {
				sf.confirmToolCode = true
			} else {
				b, ok := parseSimpleBool(val)
				if !ok {
					return sf, nil, &config.KeyError{Key: "confirm_tool_code", Value: val, Hint: "use true or false"}
				}
				sf.confirmToolCode = b
			}
		default:
			cfgArgs = append(cfgArgs, arg)
		}
	}
	return sf, cfgArgs, nil
}

func runServe(ctx context.Context, ver, com string, args []string, env map[string]string, stdin io.Reader, stdout, stderr io.Writer) int {
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if isHelpFlag(arg) {
			writeServeHelp(stdout)
			return 0
		}
	}

	sf, cfgArgs, err := parseServeFlags(args, env)
	if err != nil {
		writeConfigError(stderr, err)
		return 2
	}

	cfg, err := loadConfig(cfgArgs, env)
	if err != nil {
		writeConfigError(stderr, err)
		return 2
	}

	if err := webui.ValidateDemoMode(cfg.Mode, cfg.Demo); err != nil {
		_, _ = fmt.Fprintf(stderr, "config error: demo: %v\n", err)
		return 2
	}

	// Pre-flight mode-specific startup guards before touching DB or sockets.
	var kekProvider secrets.KEKProvider
	switch cfg.Mode {
	case "daemon":
		if sf.bind != "" {
			if err := transport.ValidateDaemonBind(sf.bind); err != nil {
				_, _ = fmt.Fprintf(stderr, "config error: bind: %v\n", err)
				return 2
			}
		}
		if cfg.Demo {
			logger := obs.NewLogger(stderr, parseLogLevel(cfg.LogLevel))
			exitCode, runErr := serveDemoDaemon(ctx, ver, com, cfg, sf, stderr, logger)
			if exitCode != 0 {
				return exitCode
			}
			if runErr != nil {
				logger.Error("demo server stopped with error", "err", runErr)
				logger.Info("shutdown complete")
				return 1
			}
			logger.Info("shutdown complete")
			return 0
		}
		kp, kErr := resolveKEKProvider(sf.kekFile, secrets.EnvKEKVar, env, true)
		if kErr != nil {
			writeKEKError(stderr, "KEK", kErr)
			return 2
		}
		if err := validateKEKProvider(ctx, kp); err != nil {
			writeKEKError(stderr, "KEK", err)
			return 2
		}
		kekProvider = kp

	case "remote":
		if strings.TrimSpace(sf.kekFile) != "" || strings.TrimSpace(env[secrets.EnvKEKVar]) != "" {
			kp, kErr := resolveKEKProvider(sf.kekFile, secrets.EnvKEKVar, env, false)
			if kErr != nil {
				writeKEKError(stderr, "KEK", kErr)
				return 2
			}
			kekProvider = kp
		}
		if err := authserver.ValidateRemoteStartup(ctx, authserver.RemoteStartupConfig{
			Mode:                   cfg.Mode,
			PublicURL:              cfg.PublicURL,
			AllowInsecurePublicURL: sf.allowInsecurePublicURL,
		}, kekProvider); err != nil {
			_, _ = fmt.Fprintf(stderr, "startup error: %v\n", err)
			return 2
		}
	}

	logger := obs.NewLogger(stderr, parseLogLevel(cfg.LogLevel))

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
		writeConfigError(stderr, err)
		return 2
	}
	if parsedDB.Scheme == "sqlite" && parsedDB.Path != "" && parsedDB.Path != ":memory:" && !strings.HasPrefix(parsedDB.Path, "file:") {
		if err := os.MkdirAll(filepath.Dir(parsedDB.Path), 0o750); err != nil {
			logger.Error("create db dir failed", "err", err)
			return 1
		}
	}

	db, err := store.Open(ctx, dbPath)
	if err != nil {
		logger.Error("open db failed", "err", err)
		return 1
	}
	if err := store.Migrate(ctx, db); err != nil {
		_ = db.Close()
		logger.Error("migrate db failed", "err", err)
		return 1
	}

	logger.Info("server starting", "mode", cfg.Mode, "version", ver, "commit", com)

	if cfg.Mode != "remote" {
		if n, sErr := transcode.SweepOrphans("", transcode.DefaultOrphanMaxAge); sErr == nil && n > 0 {
			logger.Info("swept stale transcode orphan directories", "removed", n)
		}
	}

	var runErr error
	switch cfg.Mode {
	case "local":
		clk := clock.Real{}
		ids := idgen.NewULID(clk, nil)
		secReg := obs.DefaultRegistry()
		var (
			tokStore *accounts.TokenStore
			vault    *secrets.Vault
			crmStore *crm.Store
		)
		if kp, kErr := resolveKEKProvider(sf.kekFile, secrets.EnvKEKVar, env, false); kErr == nil {
			if validateKEKProvider(ctx, kp) == nil {
				sealEnv := secrets.NewEnvelope(kp)
				tokStore = accounts.NewTokenStore(db, sealEnv, clk, secReg)
				vault = secrets.NewVault(db, sealEnv, clk)
				crmStore = crm.NewStore(db,
					crm.WithClock(clk),
					crm.WithIDGen(ids),
					crm.WithEnvelope(sealEnv),
					crm.WithVault(vault),
					crm.WithSecretRegistry(secReg),
				)
			}
		}
		effToolsets, tsErr := resolveEffectiveToolsets(cfg)
		if tsErr != nil {
			_ = db.Close()
			writeConfigError(stderr, tsErr)
			return 2
		}
		igBaseURL := strings.TrimSpace(env["THREADS_INSTAGRAM_MCP_META_BASE_URL"])
		intelStore := intel.NewStore(db, intel.WithClock(clk))
		acctReg := accounts.NewRegistry(
			db,
			tokStore,
			clk,
			ids,
			accounts.WithRequiredToolsets(effToolsets),
			accounts.WithIGBaseURL(igBaseURL),
			accounts.WithOnDisconnect(func(dCtx context.Context, accountID string) {
				_, _ = intelStore.PauseByAccount(dCtx, accountID)
			}),
		)
		tc := transcode.NewTranscoder(transcode.Config{
			Mode:         cfg.Mode,
			FFmpegPath:   cfg.Media.FFmpegPath,
			FFprobePath:  cfg.Media.FFprobePath,
			AllowHWAccel: strings.EqualFold(strings.TrimSpace(cfg.Media.FFmpegHWAccel), "auto"),
		})
		oembedClient := newOEmbedClient(igBaseURL, clk)
		adLibraryClient := newAdLibraryClient(igBaseURL, clk)
		intelUsage := intel.NewUsageTracker(0)
		byokProvider, byokErr := buildBYOKProvider(cfg, vault)
		if byokErr != nil {
			_ = db.Close()
			_, _ = fmt.Fprintf(stderr, "config error: intel_byok: %v\n", byokErr)
			return 2
		}
		configDir := resolveConfigDir(cfg, env)
		pdfRenderer := buildPDFRenderer(cfg)
		srv, initErr := mcpserver.New(mcpserver.Options{
			Version:         ver,
			Commit:          com,
			Config:          cfg,
			Clock:           clk,
			DB:              db,
			Accounts:        acctReg,
			ToolCodeEnabled: sf.confirmToolCode,
			Stderr:          stderr,
			Logger:          logger,
			DryRun:          cfg.DryRun,
			DisabledActions: cfg.Policy.DisabledActions,
			RuploadClient:   newRuploadClient(env),
			EnableMCPUI:     cfg.EnableMCPUI,
			IGAutoDMEnabled: cfg.IGDM.AutoDMEnabled,
			Transcoder:      tc,
			OEmbed:          oembedClient,
			CRM:             crmStore,
			AdLibrary:       adLibraryClient,
			Vault:           vault,
			IntelUsage:      intelUsage,
			IntelBYOK:       byokProvider,
			ConfigDir:       configDir,
			PDFRenderer:     pdfRenderer,
		})
		if initErr != nil {
			_ = db.Close()
			var ke *config.KeyError
			if errors.As(initErr, &ke) {
				writeConfigError(stderr, ke)
				return 2
			}
			_, _ = fmt.Fprintf(stderr, "error: init server: %v\n", initErr)
			return 1
		}
		inRC, ok := stdin.(io.ReadCloser)
		if !ok {
			if stdin == nil {
				inRC = io.NopCloser(strings.NewReader(""))
			} else {
				inRC = io.NopCloser(stdin)
			}
		}
		runErr = transport.ServeStdio(ctx, srv, inRC, nopWriteCloser{stdout})

	case "daemon", "remote":
		var exitCode int
		exitCode, runErr = serveHTTPMode(ctx, ver, com, cfg, sf, env, db, kekProvider, stderr, logger)
		if exitCode == 2 {
			_ = db.Close()
			return 2
		}
	}

	if closeErr := db.Close(); closeErr != nil && runErr == nil {
		runErr = closeErr
	}

	if runErr != nil {
		logger.Error("server stopped with error", "err", runErr)
		logger.Info("shutdown complete")
		return 1
	}
	logger.Info("shutdown complete")
	return 0
}

type appNotifierFunc func(context.Context, domain.Notification) error

func (f appNotifierFunc) Notify(ctx context.Context, n domain.Notification) error { return f(ctx, n) }

type appOpsAuditFunc func(context.Context, ops.AuditEvent) error

func (f appOpsAuditFunc) RecordOpEvent(ctx context.Context, ev ops.AuditEvent) error {
	return f(ctx, ev)
}

type appQuotaReleaser struct {
	ledger *quota.Ledger
	db     *store.DB
}

func (r appQuotaReleaser) Release(ctx context.Context, opID string) error {
	if r.ledger != nil {
		if err := r.ledger.ApplyPhase(ctx, opID, domain.CANCELLED); err != nil {
			return err
		}
	}
	if r.db != nil && opID != "" {
		_, _ = r.db.SQL().ExecContext(ctx,
			`UPDATE quota_ledger SET state = 'released' WHERE op_id LIKE ? AND state = 'reserved'`,
			opID+"#%",
		)
	}
	return nil
}

type appLimitSource struct {
	accounts *accounts.Registry
	threads  threads.ThreadsAPI
	db       *store.DB
}

func (s appLimitSource) PublishingLimit(ctx context.Context, accountID string) (domain.LimitSnapshot, error) {
	if s.accounts == nil || s.db == nil {
		return domain.LimitSnapshot{}, fmt.Errorf("limit source not configured")
	}
	var principal, platform string
	if err := s.db.SQL().QueryRowContext(ctx,
		`SELECT principal_id, platform FROM accounts WHERE id = ?`, accountID,
	).Scan(&principal, &platform); err != nil {
		return domain.LimitSnapshot{}, err
	}
	if platform == accounts.PlatformInstagram {
		client, _, err := s.accounts.IGClient(ctx, domain.AccountID(accountID))
		if err != nil {
			return domain.LimitSnapshot{}, err
		}
		lim, err := client.PublishingLimit(ctx)
		if err != nil {
			return domain.LimitSnapshot{}, err
		}
		return domain.LimitSnapshot{
			QuotaUsage:    lim.Used,
			QuotaTotal:    lim.Total,
			QuotaDuration: int(lim.Window.Seconds()),
		}, nil
	}
	if s.threads == nil {
		return domain.LimitSnapshot{}, fmt.Errorf("threads client not configured")
	}
	acct, err := s.accounts.Get(ctx, principal, accountID)
	if err != nil {
		return domain.LimitSnapshot{}, err
	}
	var snap domain.LimitSnapshot
	err = s.accounts.Use(ctx, principal, acct.Ref(), func(useCtx context.Context, tok accounts.Token) error {
		res, callErr := s.threads.PublishingLimit(useCtx, tok.Value, acct.MetaUserID)
		if callErr != nil {
			return callErr
		}
		snap = res
		return nil
	})
	return snap, err
}

func serveHTTPMode(
	ctx context.Context,
	ver, com string,
	cfg config.Config,
	sf serveFlags,
	procEnv map[string]string,
	db *store.DB,
	kek secrets.KEKProvider,
	stderr io.Writer,
	logger *slog.Logger,
) (int, error) {
	clk := clock.Real{}
	ids := idgen.NewULID(clk, nil)
	secReg := obs.DefaultRegistry()

	if sf.metricsToken != "" {
		secReg.Register(sf.metricsToken)
	}
	if sf.webhookVerifyToken != "" {
		secReg.Register(sf.webhookVerifyToken)
	}
	if sf.metaAppSecret != "" {
		secReg.Register(sf.metaAppSecret)
	}

	env := secrets.NewEnvelope(kek)
	vault := secrets.NewVault(db, env, clk)

	stateKey, err := loadOrCreateVaultKey(ctx, vault, vaultKeyConfirmState, secReg)
	if err != nil {
		return 1, err
	}
	defer clear(stateKey)

	csrfKey, err := loadOrCreateVaultKey(ctx, vault, vaultKeyConfirmCSRF, secReg)
	if err != nil {
		return 1, err
	}
	defer clear(csrfKey)

	pepperKey, err := loadOrCreateVaultKey(ctx, vault, vaultKeyCodePepper, secReg)
	if err != nil {
		return 1, err
	}
	defer clear(pepperKey)

	var (
		metrics = obs.NopMetrics()
		metricsHandler http.Handler
	)
	if cfg.Mode == "remote" {
		metrics, metricsHandler = obs.NewPrometheus()
	}

	effToolsets, tsErr := resolveEffectiveToolsets(cfg)
	if tsErr != nil {
		writeConfigError(stderr, tsErr)
		return 2, tsErr
	}
	ruploadClient := newRuploadClient(procEnv)

	metaBaseURL := strings.TrimSpace(procEnv["THREADS_INSTAGRAM_MCP_META_BASE_URL"])
	auditLog := audit.NewLog(db, audit.WithClock(clk), audit.WithRegistry(secReg))
	intelStore := intel.NewStore(db, intel.WithClock(clk), intel.WithAudit(auditLog))
	tokStore := accounts.NewTokenStore(db, env, clk, secReg)
	acctReg := accounts.NewRegistry(
		db,
		tokStore,
		clk,
		ids,
		accounts.WithRequiredToolsets(effToolsets),
		accounts.WithIGBaseURL(metaBaseURL),
		accounts.WithOnDisconnect(func(dCtx context.Context, accountID string) {
			_, _ = intelStore.PauseByAccount(dCtx, accountID)
		}),
	)
	thClient := threads.New(&graph.Client{
		BaseURL:   metaBaseURL,
		Doer:      &http.Client{Timeout: 30 * time.Second},
		Clock:     clk,
		AppSecret: sf.metaAppSecret,
	})
	connector := accounts.NewConnector(db, acctReg, tokStore, thClient, clk, accounts.OAuthConfig{
		ClientID:        sf.metaAppID,
		ClientSecret:    sf.metaAppSecret,
		RedirectURI:     strings.TrimRight(cfg.PublicURL, "/") + "/oauth/meta/callback",
		DefaultToolsets: effToolsets,
	})

	ledger := quota.NewLedger(db, clk, ids, nil)
	breaker := quota.NewBreaker(db, ledger, clk, auditLog, quota.BreakerConfig{})
	limitSrc := appLimitSource{accounts: acctReg, threads: thClient, db: db}
	guard := quota.NewGuard(db, ledger, limitSrc, clk, quota.GuardConfig{}, quota.WithBreaker(breaker), quota.WithLogger(logger))
	schedCfg := jobs.DefaultConfig()
	schedCfg.OwnerID = jobs.DefaultOwnerID(ids)
	schedCfg.Logger = logger
	if raw := strings.TrimSpace(procEnv[config.EnvPrefix+"JOB_LEASE"]); raw != "" {
		if d, dErr := time.ParseDuration(raw); dErr == nil && d > 0 {
			schedCfg.Lease = d
			schedCfg.Heartbeat = d / 2
		}
	}
	if raw := strings.TrimSpace(procEnv[config.EnvPrefix+"JOB_POLL_INTERVAL"]); raw != "" {
		if d, dErr := time.ParseDuration(raw); dErr == nil && d > 0 {
			schedCfg.PollInterval = d
		}
	}
	sched := jobs.New(db, clk, ids, schedCfg)

	stateCodec := confirm.NewStateCodec(stateKey)
	gate := confirm.NewGate(stateKey)
	codes := confirm.NewCodes(db, clk, pepperKey, secReg)

	var proxyNotif func(context.Context, domain.Notification) error
	notifAdapter := appNotifierFunc(func(ctx context.Context, n domain.Notification) error {
		if proxyNotif != nil {
			return proxyNotif(ctx, n)
		}
		return nil
	})
	var proxyAudit func(context.Context, ops.AuditEvent) error
	auditAdapter := appOpsAuditFunc(func(ctx context.Context, ev ops.AuditEvent) error {
		if proxyAudit != nil {
			return proxyAudit(ctx, ev)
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

	var (
		linkIssuer       *confirm.LinkIssuer
		principalFromCtx func(context.Context) string
	)
	if cfg.Mode == "remote" {
		linkIssuer = confirm.NewLinkIssuer(db, clk, cfg.PublicURL, secReg, confirm.WithLinkAudit(auditLog))
		principalFromCtx = func(ctx context.Context) string {
			id, _ := authserver.PrincipalIDFrom(ctx)
			return id
		}
	}

	tc := transcode.NewTranscoder(transcode.Config{
		Mode:         cfg.Mode,
		FFmpegPath:   cfg.Media.FFmpegPath,
		FFprobePath:  cfg.Media.FFprobePath,
		AllowHWAccel: strings.EqualFold(strings.TrimSpace(cfg.Media.FFmpegHWAccel), "auto"),
	})
	oembedClient := newOEmbedClient(metaBaseURL, clk)
	adLibraryClient := newAdLibraryClient(metaBaseURL, clk)
	intelUsage := intel.NewUsageTracker(0)
	byokProvider, byokErr := buildBYOKProvider(cfg, vault)
	if byokErr != nil {
		_, _ = fmt.Fprintf(stderr, "config error: intel_byok: %v\n", byokErr)
		return 2, byokErr
	}
	configDir := resolveConfigDir(cfg, procEnv)
	pdfRenderer := buildPDFRenderer(cfg)
	crmStore := crm.NewStore(db,
		crm.WithClock(clk),
		crm.WithIDGen(ids),
		crm.WithEnvelope(env),
		crm.WithVault(vault),
		crm.WithAudit(auditLog),
		crm.WithSecretRegistry(secReg),
	)

	srv, err := mcpserver.New(mcpserver.Options{
		Version:          ver,
		Commit:           com,
		Config:           cfg,
		Clock:            clk,
		DB:               db,
		Accounts:         acctReg,
		Connector:        connector,
		Threads:          thClient,
		Ops:              opsSvc,
		Gate:             &gate,
		Codes:            codes,
		Quota:            ledger,
		Audit:            auditLog,
		ToolCodeEnabled:  sf.confirmToolCode,
		PrincipalFromCtx: principalFromCtx,
		Stderr:           stderr,
		Logger:           logger,
		Guard:            guard,
		Breaker:          breaker,
		Executor:         executor,
		Reconciler:       reconciler,
		PublicURL:        cfg.PublicURL,
		LinkIssuer:       linkIssuer,
		StateCodec:       &stateCodec,
		Jobs:             sched,
		Metrics:          metrics,
		DryRun:           cfg.DryRun,
		DisabledActions:  cfg.Policy.DisabledActions,
		RuploadClient:    ruploadClient,
		EnableMCPUI:      cfg.EnableMCPUI,
		IGAutoDMEnabled:  cfg.IGDM.AutoDMEnabled,
		Transcoder:       tc,
		OEmbed:           oembedClient,
		CRM:              crmStore,
		AdLibrary:        adLibraryClient,
		Vault:            vault,
		IntelUsage:       intelUsage,
		IntelBYOK:        byokProvider,
		ConfigDir:        configDir,
		PDFRenderer:      pdfRenderer,
	})
	if err != nil {
		var ke *config.KeyError
		if errors.As(err, &ke) {
			writeConfigError(stderr, ke)
			return 2, ke
		}
		return 1, err
	}
	proxyNotif = srv.Notify
	proxyAudit = srv.OpsAuditHook().RecordOpEvent

	var studioSSE *webui.SSEBroker
	if cfg.WebUI.Enabled {
		studioSSE = webui.NewSSEBroker(clk)
	}
	crmAutoBinder := crm.NewAutoBinder(crmStore, crm.AutoBindConfig{
		ReadOnly:       cfg.ReadOnly,
		EnableIGDM:     cfg.IGDM.Enabled,
		EnableIGAutoDM: cfg.IGDM.AutoDMEnabled,
		OnBound: func(principalID, eventType string, data any) {
			if studioSSE != nil {
				studioSSE.Publish(principalID, eventType, data)
			}
		},
	})

	sched.Register(jobs.KindPublishScheduled, publish.NewScheduledHandler(publish.ScheduledDeps{
		DB:            db,
		Exec:          executor,
		Guard:         guard,
		Accounts:      acctReg,
		Codec:         &stateCodec,
		Enqueuer:      sched,
		Notifier:      notifAdapter,
		AuditHook:     auditAdapter,
		AuditLog:      auditLog,
		MissedGrace:   time.Duration(cfg.Scheduler.MissedGraceMinutes) * time.Minute,
		PrecreateLead: time.Duration(cfg.Scheduler.PrecreateLeadMinutes) * time.Minute,
		Clock:         clk,
		OnPublished:   crmAutoBinder,
		Logger:        logger,
	}))
	sched.Register(jobs.KindExecuteApproved, publish.NewApprovedHandler(publish.ApprovedDeps{
		DB:        db,
		Ops:       opsSvc,
		Exec:      executor,
		Enqueuer:  sched,
		Notifier:  notifAdapter,
		AuditHook: auditAdapter,
		Codec:     &stateCodec,
		Clock:     clk,
	}))
	sched.Register(jobs.KindReconcile, publish.NewReconcileHandler(reconciler))
	crmPolicy := crm.NewPolicyGate(crm.PolicyGateConfig{
		Store:       crmStore,
		Breaker:     breaker,
		RateLimiter: instagram.NewDMRateLimiter(clk),
		Clock:       clk,
		IGDMEnabled: cfg.IGDM.Enabled,
		AutoDMOn:    cfg.IGDM.AutoDMEnabled,
		ReadOnly:    cfg.ReadOnly,
		DryRun:      cfg.DryRun,
	})
	crmEngine := crm.NewEngine(crm.EngineOptions{
		Store:      crmStore,
		Dispatcher: appCRMFlowDispatcher{accounts: acctReg, db: db},
		Policy:     crmPolicy,
		Enqueuer:   sched,
		Clock:      clk,
		OnHandoffSSE: func(_ context.Context, ev crm.HandoffSSEEvent) {
			if studioSSE != nil {
				studioSSE.Publish(ev.PrincipalID, "crm_handoff", ev)
			}
		},
	})
	crmOutboxWorker := crm.NewOutboxWorker(crm.OutboxWorkerOptions{
		Store:    crmStore,
		Vault:    vault,
		Clock:    clk,
		Registry: secReg,
		OwnerID:  schedCfg.OwnerID,
		ReadOnly: cfg.ReadOnly,
	})
	sched.Register(jobs.KindCRMResume, crmEngine.ResumeJobHandler())
	sched.Register(jobs.KindCRMOutbox, crmOutboxWorker.JobHandler())

	whDeps := webhook.ProcessDeps{
		DB:          db,
		Audit:       auditLog,
		Notify:      srv,
		Clock:       clk,
		IDs:         ids,
		IGDMEnabled: cfg.IGDM.Enabled,
	}
	if cfg.IGDM.AutoDMActive() {
		autoDMStore := webhook.NewAutoDMStore(db, clk, ids)
		autoDMEval := webhook.NewAutoDMEvaluator(webhook.AutoDMOptions{
			Store:               autoDMStore,
			Dispatcher:          appAutoDMDispatcher{accounts: acctReg, db: db},
			Breaker:             breaker,
			PrivateReplyClaimer: appCRMPrivateReplyClaimer{store: crmStore},
			Audit:               auditLog,
			Clock:               clk,
			IDs:                 ids,
			Enabled:             cfg.IGDM.AutoDMActive(),
			ReadOnly:            cfg.ReadOnly,
		})
		sched.Register(jobs.KindWebhookProcess, webhook.NewProcessHandlerWithCRM(whDeps, autoDMEval, crmEngine))
	} else {
		sched.Register(jobs.KindWebhookProcess, webhook.NewProcessHandler(whDeps))
	}
	analyticsStore := analytics.NewStore(db, clk, ids)
	analyticsCollector := analytics.NewCollector(
		analyticsStore,
		appAnalyticsResolver{accounts: acctReg, threads: thClient},
		clk,
		ids,
	)
	analyticsLister := appAnalyticsLister{db: db}
	sched.Register(analytics.JobKindAnalyticsSnapshot, analytics.NewSnapshotJobHandler(
		analyticsCollector,
		analyticsLister,
		analytics.DefaultRecentMedia,
	))
	sched.Register(jobs.KindRetentionPrune, webhook.NewRetentionHandler(db, clk, webhook.DefaultRetention()))
	intelQuotaGuard := intel.NewQuotaGuard(db, breaker, intelUsage, clk, intel.QuotaGuardConfig{})
	intelResolver := appIntelSyncResolver{accounts: acctReg, threads: thClient}
	intelSyncer := intel.NewWatchlistSyncer(
		intelStore,
		intelResolver,
		intelQuotaGuard,
		sched,
		clk,
	)
	sched.Register(jobs.KindIntelWatchlistPoll, intelSyncer.NewJobHandler())
	trendRadarPoller := intel.NewTrendRadarPoller(
		intelStore,
		intelResolver,
		store.NewHashtagBudgetStore(db),
		intelQuotaGuard,
		sched,
		clk,
	)
	sched.Register(jobs.KindIntelTrendRadar, trendRadarPoller.NewJobHandler())

	draftsStore := drafts.NewStore(db, drafts.WithClock(clk))
	studioPDFRenderer := webui.PDFMediaKitRendererFunc(func(rCtx context.Context, kit analytics.MediaKit) ([]byte, error) {
		var brand pdf.BrandOptions
		if configDir != "" {
			if loaded, lErr := pdf.LoadBrandConfig(configDir, cfg.Mode == "remote"); lErr == nil {
				brand = loaded
			}
		}
		var buf bytes.Buffer
		if _, rErr := pdfRenderer.Render(rCtx, pdf.RenderInput{Kit: kit, Brand: brand}, &buf); rErr != nil {
			return nil, rErr
		}
		return buf.Bytes(), nil
	})
	studioDecider := &confirm.StudioDecider{
		DB:         db,
		Ops:        opsSvc,
		Jobs:       sched,
		Audit:      auditLog,
		Clock:      clk,
		GrantCodec: &stateCodec,
	}
	reviewLinkStore := webui.NewReviewLinkStore(db, clk, ids, secReg)
	reviewOpSvc := webui.NewDBReviewOpService(db, studioDecider, clk)

	// Build the underlying MCP HTTP handler via an internal mux so we can wrap /mcp with
	// DaemonGuard (daemon mode) or RSMiddleware (remote mode).
	innerMux := http.NewServeMux()
	mcpHandler := transport.NewHTTP(innerMux, srv)

	mux := http.NewServeMux()

	bindHost := sf.bind
	if bindHost == "" {
		bindHost = "127.0.0.1"
	}
	port := sf.port
	if !sf.portSet {
		if cfg.Mode == "daemon" {
			port = transport.DefaultDaemonPort
		} else {
			port = defaultRemotePort
		}
	}

	ln, err := net.Listen("tcp", net.JoinHostPort(bindHost, strconv.Itoa(port)))
	if err != nil {
		return 1, err
	}
	actualPort := port
	if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok {
		actualPort = tcpAddr.Port
	}

	switch cfg.Mode {
	case "daemon":
		if _, err := transport.LoadOrCreateDaemonToken(ctx, vault, secReg); err != nil {
			_ = ln.Close()
			return 1, err
		}
		guardCfg := transport.DaemonGuardConfig{
			Port: actualPort,
			Bearer: func() []byte {
				raw, gErr := vault.Get(context.Background(), transport.DaemonBearerVaultKey)
				if gErr != nil {
					return nil
				}
				return raw
			},
		}
		mux.Handle("/mcp", transport.DaemonGuard(guardCfg, mcpHandler))
		mux.Handle("/metrics", obs.MetricsHandler(cfg.Mode, sf.metricsToken, nil))
		if cfg.WebUI.Enabled {
			webui.Mount(mux, webui.Deps{
				Enabled:        true,
				Mode:           cfg.Mode,
				DaemonPort:     actualPort,
				DaemonBearer:   guardCfg.Bearer,
				ReadOnly:       cfg.ReadOnly,
				DryRun:         cfg.DryRun,
				DB:             db,
				Ops:            opsSvc,
				Drafts:         draftsStore,
				Analytics:      analyticsStore,
				Jobs:           sched,
				StudioDecider:  studioDecider,
				Audit:          auditLog,
				CSRFKey:        csrfKey,
				Vault:          vault,
				Clock:          clk,
				Secrets:        secReg,
				SSE:            studioSSE,
				PDFRenderer:    studioPDFRenderer,
				CRMFlows:       appWebUICRMFlowService{store: crmStore, clk: clk},
				CRMLeads:       appWebUICRMLeadService{store: crmStore},
				EnableIGDM:     cfg.IGDM.Enabled,
				EnableIGAutoDM: cfg.IGDM.AutoDMEnabled,
				ReviewLinks:    reviewLinkStore,
				ReviewOps:      reviewOpSvc,
			})
		}

	case "remote":
		sessions := authserver.NewSessionStore(db, clk, cfg.PublicURL, secReg)
		threadsAuth := authserver.NewThreadsAuthenticator(authserver.ThreadsAuthConfig{
			PublicURL: cfg.PublicURL,
			DB:        db,
			Clock:     clk,
			Registry:  acctReg,
			Tokens:    tokStore,
			Connector: connector,
			API:       thClient,
			OAuth: accounts.OAuthConfig{
				ClientID:        sf.metaAppID,
				ClientSecret:    sf.metaAppSecret,
				RedirectURI:     strings.TrimRight(cfg.PublicURL, "/") + "/oauth/meta/callback",
				DefaultToolsets: effToolsets,
			},
			Sessions:  sessions,
			Audit:     auditLog,
			SecretReg: secReg,
		})
		var statelessDCRSecret []byte
		if cfg.Remote.StatelessDCR {
			statelessDCRSecret = deriveStatelessDCRSecret(stateKey)
			defer clear(statelessDCRSecret)
		}
		asSrv := authserver.New(authserver.Config{
			PublicURL:          cfg.PublicURL,
			DB:                 db,
			Clock:              clk,
			IDs:                ids,
			Auth:               threadsAuth,
			Audit:              auditLog,
			Registry:           secReg,
			Metrics:            metrics,
			StatelessDCR:       cfg.Remote.StatelessDCR,
			StatelessDCRSecret: statelessDCRSecret,
		})

		prmURL := authserver.PRMURL(cfg.PublicURL)
		verifier := authserver.NewOpaqueVerifier(db, clk, authserver.ResourceURL(cfg.PublicURL), secReg)

		mux.Handle("/.well-known/oauth-protected-resource", withRouteMetrics(metrics, "/.well-known/*", authserver.PRMHandler(cfg.PublicURL, nil)))
		asMux := http.NewServeMux()
		asSrv.Routes(asMux)
		mux.Handle("/.well-known/oauth-authorization-server", withRouteMetrics(metrics, "/.well-known/*", asMux))
		mux.Handle("/authorize", withRouteMetrics(metrics, "/authorize", asMux))
		mux.Handle("/token", withRouteMetrics(metrics, "/token", asMux))
		mux.Handle("/register", withRouteMetrics(metrics, "/register", asMux))
		mux.Handle("/oauth/meta/callback", withRouteMetrics(metrics, "/oauth/meta/callback", http.HandlerFunc(asSrv.HandleAuthCallback)))

		mux.Handle("/mcp", withRouteMetrics(metrics, "/mcp", authserver.RSMiddleware(verifier, prmURL, mcpHandler)))

		approvalPage := confirm.NewApprovalPage(confirm.PageDeps{
			Links:      linkIssuer,
			Ops:        opsSvc,
			Jobs:       sched,
			Sessions:   confirm.NewCookieSessionLookup(db, clk),
			Audit:      auditLog,
			Clock:      clk,
			CSRFKey:    csrfKey,
			GrantCodec: &stateCodec,
		})
		mux.Handle("/approve/", withRouteMetrics(metrics, "/approve/*", approvalPage))

		whHandler := buildWebhookRouteHandler(db, clk, sched, auditLog, metrics, sf.webhookVerifyToken, sf.metaAppSecret, cfg.IGDM.Enabled)
		mux.Handle("/webhooks/threads", withRouteMetrics(metrics, "/webhooks/*", whHandler))
		mux.Handle("/webhooks/instagram", withRouteMetrics(metrics, "/webhooks/*", whHandler))

		mux.Handle("/metrics", obs.MetricsHandler(cfg.Mode, sf.metricsToken, metricsHandler))
		if cfg.WebUI.Enabled {
			webui.Mount(mux, webui.Deps{
				Enabled:        true,
				Mode:           cfg.Mode,
				PublicURL:      cfg.PublicURL,
				ReadOnly:       cfg.ReadOnly,
				DryRun:         cfg.DryRun,
				DB:             db,
				Ops:            opsSvc,
				Drafts:         draftsStore,
				Analytics:      analyticsStore,
				Jobs:           sched,
				StudioDecider:  studioDecider,
				Audit:          auditLog,
				Sessions:       sessions,
				TokenVerifier:  verifier,
				CSRFKey:        csrfKey,
				Vault:          vault,
				Clock:          clk,
				Secrets:        secReg,
				SSE:            studioSSE,
				PDFRenderer:    studioPDFRenderer,
				CRMFlows:       appWebUICRMFlowService{store: crmStore, clk: clk},
				CRMLeads:       appWebUICRMLeadService{store: crmStore},
				EnableIGDM:     cfg.IGDM.Enabled,
				EnableIGAutoDM: cfg.IGDM.AutoDMEnabled,
				ReviewLinks:    reviewLinkStore,
				ReviewOps:      reviewOpSvc,
			})
		}
	}

	schedCtx, cancelSched := context.WithCancel(ctx)
	schedDone := make(chan struct{})
	go func() {
		defer close(schedDone)
		_ = sched.Run(schedCtx)
	}()

	var snapshotDone chan struct{}
	if cfg.Analytics.SnapshotIntervalHours > 0 {
		interval := time.Duration(cfg.Analytics.SnapshotIntervalHours) * time.Hour
		snapshotDone = make(chan struct{})
		go func() {
			defer close(snapshotDone)
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for {
				select {
				case <-schedCtx.Done():
					return
				case <-ticker.C:
					now := clk.Now().UTC()
					dedupeKey := fmt.Sprintf("analytics_snapshot:%d", now.Truncate(interval).Unix())
					if _, enqErr := sched.Enqueue(schedCtx, jobs.Job{
						Kind:      analytics.JobKindAnalyticsSnapshot,
						DedupeKey: dedupeKey,
					}, now); enqErr != nil && schedCtx.Err() == nil {
						logger.Warn("enqueue periodic analytics snapshot failed", "err", enqErr)
					}
				}
			}
		}()
	}

	httpSrv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("http listening", "addr", ln.Addr().String())
		if sErr := httpSrv.Serve(ln); sErr != nil && !errors.Is(sErr, http.ErrServerClosed) {
			errCh <- sErr
			return
		}
		errCh <- nil
	}()

	var serveErr error
	select {
	case serveErr = <-errCh:
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
		serveErr = <-errCh
	}

	cancelSched()
	if snapshotDone != nil {
		<-snapshotDone
	}
	<-schedDone
	return 0, serveErr
}

func serveDemoDaemon(
	ctx context.Context,
	ver, com string,
	cfg config.Config,
	sf serveFlags,
	stderr io.Writer,
	logger *slog.Logger,
) (int, error) {
	if err := webui.ValidateDemoMode(cfg.Mode, cfg.Demo); err != nil {
		_, _ = fmt.Fprintf(stderr, "config error: demo: %v\n", err)
		return 2, err
	}

	clk := clock.Real{}
	deps, err := webui.NewDemoDeps(clk)
	if err != nil {
		logger.Error("init demo mode failed", "err", err)
		return 1, err
	}
	defer func() {
		if deps.DB != nil {
			_ = deps.DB.Close()
		}
	}()

	bindHost := sf.bind
	if bindHost == "" {
		bindHost = "127.0.0.1"
	}
	port := sf.port
	if !sf.portSet {
		port = transport.DefaultDaemonPort
	}

	ln, err := net.Listen("tcp", net.JoinHostPort(bindHost, strconv.Itoa(port)))
	if err != nil {
		return 1, err
	}
	actualPort := port
	if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok {
		actualPort = tcpAddr.Port
	}

	deps.DaemonPort = actualPort
	deps.ReadOnly = cfg.ReadOnly
	deps.DryRun = cfg.DryRun

	srv, err := mcpserver.New(mcpserver.Options{
		Version:         ver,
		Commit:          com,
		Config:          cfg,
		Clock:           clk,
		DB:              deps.DB,
		Stderr:          stderr,
		Logger:          logger,
		DryRun:          cfg.DryRun,
		DisabledActions: cfg.Policy.DisabledActions,
		EnableMCPUI:     cfg.EnableMCPUI,
		IGAutoDMEnabled: cfg.IGDM.AutoDMEnabled,
	})
	if err != nil {
		_ = ln.Close()
		var ke *config.KeyError
		if errors.As(err, &ke) {
			writeConfigError(stderr, ke)
			return 2, ke
		}
		return 1, err
	}

	innerMux := http.NewServeMux()
	mcpHandler := transport.NewHTTP(innerMux, srv)

	mux := http.NewServeMux()
	guardCfg := transport.DaemonGuardConfig{
		Port:   actualPort,
		Bearer: deps.DaemonBearer,
	}
	mux.Handle("/mcp", transport.DaemonGuard(guardCfg, mcpHandler))
	mux.Handle("/metrics", obs.MetricsHandler(cfg.Mode, sf.metricsToken, nil))
	if cfg.WebUI.Enabled {
		webui.Mount(mux, deps)
	}

	schedCtx, cancelSched := context.WithCancel(ctx)
	var schedDone chan struct{}
	if deps.Jobs != nil {
		schedDone = make(chan struct{})
		go func() {
			defer close(schedDone)
			_ = deps.Jobs.Run(schedCtx)
		}()
	}

	httpSrv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		addr := ln.Addr().String()
		logger.Info("demo server listening", "mode", cfg.Mode, "addr", addr, "demo", true)
		if cfg.WebUI.Enabled && stderr != nil {
			_, _ = fmt.Fprintf(stderr, "Web Studio Demo ready: http://%s/studio (zero credentials required)\n", addr)
		}
		if sErr := httpSrv.Serve(ln); sErr != nil && !errors.Is(sErr, http.ErrServerClosed) {
			errCh <- sErr
			return
		}
		errCh <- nil
	}()

	var serveErr error
	select {
	case serveErr = <-errCh:
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
		serveErr = <-errCh
	}

	cancelSched()
	if schedDone != nil {
		<-schedDone
	}
	return 0, serveErr
}

func buildWebhookRouteHandler(
	db *store.DB,
	clk clock.Clock,
	enq jobs.Enqueuer,
	auditLog *audit.Log,
	metrics obs.Metrics,
	verifyToken string,
	appSecret string,
	igDMEnabled bool,
) http.Handler {
	challengeH := webhook.NewChallengeHandlerWithMetrics(
		webhook.TokenSourceFunc(func(context.Context) (string, error) {
			return verifyToken, nil
		}),
		metrics,
	)
	postH := webhook.NewPostHandler(webhook.PostDeps{
		Secrets: webhook.SecretSourceFunc(func(context.Context, webhook.Platform) ([]byte, error) {
			if appSecret == "" {
				return nil, errors.New("webhook app secret not configured")
			}
			return []byte(appSecret), nil
		}),
		Sink:    webhook.NewSinkWithOptions(db, clk, enq, metrics, webhook.SinkOptions{IGDMEnabled: igDMEnabled}),
		Audit:   auditLog,
		Clock:   clk,
		Metrics: metrics,
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			challengeH.ServeHTTP(w, r)
		case http.MethodPost:
			postH.ServeHTTP(w, r)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
}

type statusRecorder struct {
	http.ResponseWriter
	code int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.code = code
	sr.ResponseWriter.WriteHeader(code)
}

func (sr *statusRecorder) Flush() {
	if f, ok := sr.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func withRouteMetrics(m obs.Metrics, routeTemplate string, next http.Handler) http.Handler {
	if m == nil || next == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sr := &statusRecorder{ResponseWriter: w, code: http.StatusOK}
		next.ServeHTTP(sr, r)
		m.HTTPRequest(routeTemplate, sr.code)
	})
}

func resolveEffectiveToolsets(cfg config.Config) ([]string, error) {
	if profile := strings.TrimSpace(cfg.Tools); profile != "" {
		return tools.ResolveToolsProfile(profile, cfg.IGDM.Enabled)
	}
	return cfg.Toolsets, nil
}

func resolveConfigDir(cfg config.Config, env map[string]string) string {
	if p := strings.TrimSpace(cfg.Config); p != "" {
		return filepath.Dir(p)
	}
	if home := strings.TrimSpace(env["HOME"]); home != "" {
		return filepath.Join(home, ".threads-instagram-mcp")
	}
	return ""
}

func buildPDFRenderer(cfg config.Config) pdf.Renderer {
	if strings.EqualFold(strings.TrimSpace(cfg.Analytics.PDFRenderer), "typst") && cfg.Mode != "remote" {
		return pdf.NewTypstRenderer(pdf.TypstConfig{
			TypstPath: cfg.Analytics.TypstPath,
			Mode:      cfg.Mode,
		})
	}
	return pdf.NewFPDFRenderer()
}

func buildBYOKProvider(cfg config.Config, vault *secrets.Vault) (intel.EnrichmentProvider, error) {
	if !cfg.IntelBYOK.Active() {
		return nil, nil
	}
	return intel.NewHTTPBYOKProvider(intel.BYOKConfig{
		Enabled:       cfg.IntelBYOK.Enabled,
		Ack:           cfg.IntelBYOK.Ack,
		BaseURL:       cfg.IntelBYOK.ProviderURL,
		AllowHosts:    cfg.IntelBYOK.ProviderAllowHosts,
		AllowLoopback: cfg.IntelBYOK.ProviderAllowLoopback,
		Mode:          cfg.Mode,
	}, intel.NewVaultBYOKKeyProvider(vault))
}

func newRuploadClient(env map[string]string) *instagram.RuploadClient {
	if base := strings.TrimSpace(env[config.EnvPrefix+"RUPLOAD_BASE_URL"]); base != "" {
		return instagram.NewRuploadClient(instagram.WithRuploadBaseURL(base))
	}
	return instagram.NewRuploadClient()
}

func loadConfig(args []string, env map[string]string) (config.Config, error) {
	cfgPath := findConfigPath(args, env)
	var fileBytes []byte
	if cfgPath != "" {
		b, err := os.ReadFile(cfgPath) // #nosec G304 -- user-configured config file path
		if err != nil {
			return config.Config{}, &config.KeyError{
				Key:   "config",
				Value: cfgPath,
				Hint:  fmt.Sprintf("cannot read config file: %v", err),
			}
		}
		fileBytes = b
	}
	return config.Load(config.Sources{
		Args: args,
		Env:  env,
		File: fileBytes,
	})
}

func findConfigPath(args []string, env map[string]string) string {
	path := env[config.EnvPrefix+"CONFIG"]
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		if strings.HasPrefix(arg, "--config=") {
			path = strings.TrimPrefix(arg, "--config=")
		} else if strings.HasPrefix(arg, "-config=") {
			path = strings.TrimPrefix(arg, "-config=")
		} else if (arg == "--config" || arg == "-config") && i+1 < len(args) {
			i++
			path = args[i]
		}
	}
	return path
}

func writeConfigError(w io.Writer, err error) {
	var ke *config.KeyError
	if errors.As(err, &ke) {
		if ke.Key == "mode" {
			_, _ = fmt.Fprintf(w, "config error: %s: unknown mode %q (%s)\n", ke.Key, ke.Value, ke.Hint)
			return
		}
		_, _ = fmt.Fprintf(w, "config error: %s: %s\n", ke.Key, ke.Hint)
		return
	}
	_, _ = fmt.Fprintf(w, "config error: %v\n", err)
}

func parseLogLevel(lvl string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(lvl)) {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

type nopWriteCloser struct {
	io.Writer
}

func (nopWriteCloser) Close() error { return nil }

type appAnalyticsLister struct {
	db *store.DB
}

func (l appAnalyticsLister) ListActiveAccounts(ctx context.Context) ([]analytics.AccountWithPrincipal, error) {
	if l.db == nil {
		return nil, nil
	}
	rows, err := l.db.SQL().QueryContext(ctx,
		`SELECT id, principal_id, handle, platform, meta_user_id, auth_profile
		 FROM accounts WHERE status = 'active' ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []analytics.AccountWithPrincipal
	for rows.Next() {
		var (
			id, principal, handle, platform, metaUserID, authProfile string
		)
		if err := rows.Scan(&id, &principal, &handle, &platform, &metaUserID, &authProfile); err != nil {
			return nil, err
		}
		out = append(out, analytics.AccountWithPrincipal{
			PrincipalID: principal,
			Account: analytics.AccountTarget{
				AccountID:   id,
				Handle:      handle,
				Platform:    platform,
				MetaUserID:  metaUserID,
				AuthProfile: authProfile,
			},
		})
	}
	return out, rows.Err()
}

type appAnalyticsResolver struct {
	accounts *accounts.Registry
	threads  threads.ThreadsAPI
}

func (r appAnalyticsResolver) ThreadsReader(_ context.Context, principalID string, acct analytics.AccountTarget) (analytics.ThreadsReader, error) {
	if r.accounts == nil || r.threads == nil {
		return nil, errors.New("threads analytics reader is not configured")
	}
	return appThreadsAnalyticsReader{
		accounts:    r.accounts,
		api:         r.threads,
		principalID: principalID,
		ref: domain.AccountRef{
			ID:         acct.AccountID,
			Platform:   accounts.PlatformThreads,
			MetaUserID: acct.MetaUserID,
			Handle:     acct.Handle,
		},
	}, nil
}

func (r appAnalyticsResolver) InstagramReader(ctx context.Context, _ string, acct analytics.AccountTarget) (analytics.InstagramReader, error) {
	if r.accounts == nil {
		return nil, errors.New("instagram analytics reader is not configured")
	}
	client, _, err := r.accounts.IGClient(ctx, domain.AccountID(acct.AccountID))
	if err != nil {
		return nil, err
	}
	return client, nil
}

type appThreadsAnalyticsReader struct {
	accounts    *accounts.Registry
	api         threads.ThreadsAPI
	principalID string
	ref         domain.AccountRef
}

func (b appThreadsAnalyticsReader) Me(ctx context.Context) (threads.Profile, error) {
	var out threads.Profile
	err := b.accounts.Use(ctx, b.principalID, b.ref, func(useCtx context.Context, tok accounts.Token) error {
		p, err := b.api.Me(useCtx, tok.Value)
		if err != nil {
			return err
		}
		out = p
		return nil
	})
	return out, err
}

func (b appThreadsAnalyticsReader) UserInsights(ctx context.Context, userID string, opts threads.UserInsightsOptions) ([]threads.InsightMetric, error) {
	var out []threads.InsightMetric
	err := b.accounts.Use(ctx, b.principalID, b.ref, func(useCtx context.Context, tok accounts.Token) error {
		ms, err := b.api.UserInsights(useCtx, tok.Value, userID, opts)
		if err != nil {
			return err
		}
		out = ms
		return nil
	})
	return out, err
}

func (b appThreadsAnalyticsReader) ListPosts(ctx context.Context, userID string, opts threads.ListPostsOptions) (threads.PostPage, error) {
	var out threads.PostPage
	err := b.accounts.Use(ctx, b.principalID, b.ref, func(useCtx context.Context, tok accounts.Token) error {
		p, err := b.api.ListPosts(useCtx, tok.Value, userID, opts)
		if err != nil {
			return err
		}
		out = p
		return nil
	})
	return out, err
}

func (b appThreadsAnalyticsReader) MediaInsights(ctx context.Context, postID string, metrics []string) ([]threads.InsightMetric, error) {
	var out []threads.InsightMetric
	err := b.accounts.Use(ctx, b.principalID, b.ref, func(useCtx context.Context, tok accounts.Token) error {
		ms, err := b.api.MediaInsights(useCtx, tok.Value, postID, metrics)
		if err != nil {
			return err
		}
		out = ms
		return nil
	})
	return out, err
}

func deriveStatelessDCRSecret(stateKey []byte) []byte {
	mac := hmac.New(sha256.New, stateKey)
	_, _ = mac.Write([]byte("threads-instagram-mcp:stateless-dcr:v1"))
	return mac.Sum(nil)
}

type appAutoDMDispatcher struct {
	accounts *accounts.Registry
	db       *store.DB
}

func (d appAutoDMDispatcher) SendPrivateReply(ctx context.Context, accountID, commentID, text string) (string, error) {
	if d.accounts == nil {
		return "", errors.New("instagram accounts registry is not configured")
	}
	client, _, err := d.accounts.IGClient(ctx, domain.AccountID(accountID))
	if err != nil {
		return "", err
	}
	eng, ok := client.(instagram.EngagementClient)
	if !ok {
		return "", errors.New("instagram client does not implement EngagementClient")
	}
	dmBase := "me"
	if d.db != nil && d.db.SQL() != nil {
		var metaUserID string
		if qErr := d.db.SQL().QueryRowContext(ctx,
			`SELECT meta_user_id FROM accounts WHERE id = ?`, accountID,
		).Scan(&metaUserID); qErr == nil && strings.TrimSpace(metaUserID) != "" {
			dmBase = strings.TrimSpace(metaUserID)
		}
	}
	return eng.SendPrivateReply(ctx, dmBase, commentID, text)
}

func (d appAutoDMDispatcher) ReplyComment(ctx context.Context, accountID, commentID, text string) (string, error) {
	if d.accounts == nil {
		return "", errors.New("instagram accounts registry is not configured")
	}
	client, _, err := d.accounts.IGClient(ctx, domain.AccountID(accountID))
	if err != nil {
		return "", err
	}
	return client.ReplyComment(ctx, commentID, text)
}

func newOEmbedClient(metaBaseURL string, clk clock.Clock) oembed.Client {
	hc := &http.Client{Timeout: 15 * time.Second}
	if strings.TrimSpace(metaBaseURL) == "" {
		return oembed.NewFromDoer(hc)
	}
	return oembed.New(
		&graph.Client{
			BaseURL: metaBaseURL,
			Version: oembed.DefaultIGVersion,
			Doer:    hc,
			Clock:   clk,
		},
		&graph.Client{
			BaseURL: metaBaseURL,
			Version: oembed.DefaultThreadsVersion,
			Doer:    hc,
			Clock:   clk,
		},
	)
}

type appIntelSyncResolver struct {
	accounts *accounts.Registry
	threads  threads.ThreadsAPI
}

func (r appIntelSyncResolver) ResolveIG(ctx context.Context, principalID, accountID string) (intel.AccountCredentials, instagram.DiscoveryClient, error) {
	if r.accounts == nil {
		return intel.AccountCredentials{}, nil, errors.New("accounts registry is not configured")
	}
	acct, err := r.accounts.Get(ctx, principalID, accountID)
	if err != nil {
		return intel.AccountCredentials{}, nil, err
	}
	creds := intel.AccountCredentials{
		AccountID:   acct.ID,
		Platform:    intel.PlatformInstagram,
		MetaUserID:  acct.MetaUserID,
		AuthProfile: acct.AuthProfile,
		Handle:      acct.Handle,
	}
	if domain.AuthProfile(acct.AuthProfile) == domain.AuthIGLogin {
		return creds, nil, nil
	}
	client, _, err := r.accounts.IGClient(ctx, domain.AccountID(acct.ID))
	if err != nil {
		return creds, nil, err
	}
	dc, ok := client.(instagram.DiscoveryClient)
	if !ok {
		return creds, nil, errors.New("instagram discovery client is not available")
	}
	return creds, dc, nil
}

func (r appIntelSyncResolver) ResolveThreads(ctx context.Context, principalID, accountID string) (intel.AccountCredentials, threads.ThreadsAPI, error) {
	if r.accounts == nil || r.threads == nil {
		return intel.AccountCredentials{}, nil, errors.New("threads client or accounts registry is not configured")
	}
	acct, err := r.accounts.Get(ctx, principalID, accountID)
	if err != nil {
		return intel.AccountCredentials{}, nil, err
	}
	var token string
	if err := r.accounts.Use(ctx, principalID, acct.Ref(), func(_ context.Context, tok accounts.Token) error {
		token = tok.Value
		return nil
	}); err != nil {
		return intel.AccountCredentials{}, nil, err
	}
	return intel.AccountCredentials{
		AccountID:  acct.ID,
		Platform:   intel.PlatformThreads,
		MetaUserID: acct.MetaUserID,
		Handle:     acct.Handle,
		Token:      token,
	}, r.threads, nil
}
