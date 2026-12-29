package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/intel"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
)

func writeIntelBYOKCLIHelp(w io.Writer) {
	_, _ = fmt.Fprintln(w, "usage: threads-instagram-mcp intel byok set-key [--key-stdin | --key-env=VAR] [--principal=default] [--db=URL|--db-path=PATH] [--kek-file=PATH] [--help|-h]")
	_, _ = fmt.Fprintln(w, "  Seals the external BYOK enrichment API key into vault:intel.byok.<principal> (never pass raw keys in argv).")
}

// RunIntelBYOKCLI dispatches `threads-instagram-mcp intel byok ...` subcommands for Gate 12 wiring.
func RunIntelBYOKCLI(ctx context.Context, args []string, env map[string]string, stdin io.Reader, stdout, stderr io.Writer) int {
	return runIntelBYOKCLI(ctx, args, env, stdin, stdout, stderr)
}

func runIntelBYOKCLI(ctx context.Context, args []string, env map[string]string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) > 0 && isHelpFlag(args[0]) {
		writeIntelBYOKCLIHelp(stdout)
		return 0
	}
	if len(args) < 2 {
		writeIntelBYOKCLIHelp(stderr)
		return 2
	}
	if args[0] != "byok" || args[1] != "set-key" {
		_, _ = fmt.Fprintf(stderr, "error: unknown intel byok subcommand %q; expected: intel byok set-key\n", strings.Join(args[:2], " "))
		return 2
	}
	return runIntelBYOKSetKey(ctx, args[2:], env, stdin, stdout, stderr)
}

func runIntelBYOKSetKey(ctx context.Context, args []string, env map[string]string, stdin io.Reader, stdout, stderr io.Writer) int {
	var (
		dbPath    string
		kekFile   string
		principal = "default"
		keyStdin  bool
		keyEnv    string
	)

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if isHelpFlag(arg) {
			writeIntelBYOKCLIHelp(stdout)
			return 0
		}
		switch {
		// Explicitly reject raw --key flag to prevent ps/shell-history secret leaks; never echo value.
		case arg == "--key" || arg == "-key" || strings.HasPrefix(arg, "--key=") || strings.HasPrefix(arg, "-key="):
			_, _ = fmt.Fprintln(stderr, "error: --key flag is forbidden to prevent leaking secrets in argv; pass --key-stdin or --key-env=VAR instead")
			return 2

		case arg == "--key-stdin" || arg == "-key-stdin":
			keyStdin = true

		case arg == "--key-env" || arg == "-key-env":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "error: missing value for --key-env")
				return 2
			}
			i++
			keyEnv = args[i]
		case strings.HasPrefix(arg, "--key-env="):
			keyEnv = strings.TrimPrefix(arg, "--key-env=")
		case strings.HasPrefix(arg, "-key-env="):
			keyEnv = strings.TrimPrefix(arg, "-key-env=")

		case arg == "--principal" || arg == "-principal":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "error: missing value for --principal")
				return 2
			}
			i++
			principal = strings.TrimSpace(args[i])
		case strings.HasPrefix(arg, "--principal="):
			principal = strings.TrimSpace(strings.TrimPrefix(arg, "--principal="))
		case strings.HasPrefix(arg, "-principal="):
			principal = strings.TrimSpace(strings.TrimPrefix(arg, "-principal="))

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

		default:
			if strings.HasPrefix(arg, "-") {
				_, _ = fmt.Fprintf(stderr, "error: unknown flag %q for intel byok set-key\n", strings.SplitN(arg, "=", 2)[0])
			} else {
				_, _ = fmt.Fprintln(stderr, "error: positional arguments are not allowed; pipe the key via --key-stdin or set --key-env=VAR")
			}
			return 2
		}
	}

	if principal == "" {
		_, _ = fmt.Fprintln(stderr, "error: --principal must not be empty")
		return 2
	}
	if strings.ContainsAny(principal, " \t\r\n/\\:") {
		_, _ = fmt.Fprintln(stderr, "error: --principal contains invalid characters")
		return 2
	}

	if keyStdin && keyEnv != "" {
		_, _ = fmt.Fprintln(stderr, "error: specify only one of --key-stdin or --key-env=VAR")
		return 2
	}
	if !keyStdin && keyEnv == "" {
		_, _ = fmt.Fprintln(stderr, "error: key input required; pass --key-stdin or --key-env=VAR (never pass keys in argv)")
		return 2
	}

	var rawKey string
	if keyStdin {
		if stdin == nil {
			_, _ = fmt.Fprintln(stderr, "error: stdin is empty; pipe key on stdin")
			return 2
		}
		reader := bufio.NewReader(stdin)
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			_, _ = fmt.Fprintf(stderr, "error: read key from stdin: %v\n", err)
			return 1
		}
		rawKey = strings.TrimSpace(line)
	} else {
		rawKey = strings.TrimSpace(env[keyEnv])
	}

	if rawKey == "" {
		_, _ = fmt.Fprintln(stderr, "error: key is empty")
		return 2
	}

	reg := obs.NewSecretRegistry()
	reg.Register(rawKey)
	obs.DefaultRegistry().Register(rawKey)

	kekProvider, err := resolveKEKProvider(kekFile, secrets.EnvKEKVar, env, true)
	if err != nil {
		writeKEKError(stderr, "intel byok set-key", err)
		return 2
	}
	if err := validateKEKProvider(ctx, kekProvider); err != nil {
		writeKEKError(stderr, "intel byok set-key", err)
		return 2
	}

	db, err := openAndMigrateCLIDB(ctx, dbPath, env)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: open db: %s\n", reg.RedactString(err.Error()))
		return 1
	}
	defer func() { _ = db.Close() }()

	vault := secrets.NewVault(db, secrets.NewEnvelope(kekProvider), clock.Real{})
	keyBytes := []byte(rawKey)
	defer clear(keyBytes)

	vaultKey := intel.BYOKVaultKey(principal)
	if err := vault.Put(ctx, vaultKey, keyBytes); err != nil {
		_, _ = fmt.Fprintf(stderr, "error: seal BYOK key: %s\n", reg.RedactString(err.Error()))
		return 1
	}

	b, err := json.Marshal(map[string]any{
		"status":    "sealed",
		"principal": principal,
		"vault_key": "vault:" + vaultKey,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: marshal output: %s\n", reg.RedactString(err.Error()))
		return 1
	}
	_, _ = fmt.Fprintln(stdout, reg.RedactString(string(b)))
	return 0
}
