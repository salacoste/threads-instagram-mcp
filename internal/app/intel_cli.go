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

func writeIntelCLIHelp(w io.Writer) {
	_, _ = fmt.Fprintln(w, "usage:")
	_, _ = fmt.Fprintln(w, "  threads-instagram-mcp intel ad-library set-token [--token-stdin | --token-env=VAR] [--db=URL|--db-path=PATH] [--kek-file=PATH] [--help|-h]")
	_, _ = fmt.Fprintln(w, "    Seals the Meta Ad Library access token into vault:meta.ad_library_token (never pass raw tokens in argv).")
	_, _ = fmt.Fprintln(w, "  threads-instagram-mcp intel byok set-key [--key-stdin | --key-env=VAR] [--principal=default] [--db=URL|--db-path=PATH] [--kek-file=PATH] [--help|-h]")
	_, _ = fmt.Fprintln(w, "    Seals the external BYOK enrichment API key into vault:intel.byok.<principal> (never pass raw keys in argv).")
}

// RunIntelCLI dispatches `threads-instagram-mcp intel ...` subcommands for Gate 11/12 wiring.
func RunIntelCLI(ctx context.Context, args []string, env map[string]string, stdin io.Reader, stdout, stderr io.Writer) int {
	return runIntelCLI(ctx, args, env, stdin, stdout, stderr)
}

func runIntelCLI(ctx context.Context, args []string, env map[string]string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) > 0 && isHelpFlag(args[0]) {
		writeIntelCLIHelp(stdout)
		return 0
	}
	if len(args) == 0 {
		writeIntelCLIHelp(stderr)
		return 2
	}
	if args[0] == "byok" {
		if len(args) == 1 {
			writeIntelBYOKCLIHelp(stderr)
			return 2
		}
		if isHelpFlag(args[1]) {
			writeIntelBYOKCLIHelp(stdout)
			return 0
		}
		return RunIntelBYOKCLI(ctx, args, env, stdin, stdout, stderr)
	}
	if len(args) < 2 {
		writeIntelCLIHelp(stderr)
		return 2
	}
	if args[0] != "ad-library" || args[1] != "set-token" {
		_, _ = fmt.Fprintf(stderr, "error: unknown intel subcommand %q; expected: intel ad-library set-token | intel byok set-key\n", strings.Join(args[:2], " "))
		return 2
	}
	return runIntelAdLibrarySetToken(ctx, args[2:], env, stdin, stdout, stderr)
}

func runIntelAdLibrarySetToken(ctx context.Context, args []string, env map[string]string, stdin io.Reader, stdout, stderr io.Writer) int {
	var (
		dbPath     string
		kekFile    string
		tokenStdin bool
		tokenEnv   string
	)

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if isHelpFlag(arg) {
			writeIntelCLIHelp(stdout)
			return 0
		}
		switch {
		// Explicitly reject raw --token flag to prevent ps/shell-history secret leaks; never echo value.
		case arg == "--token" || arg == "-token" || strings.HasPrefix(arg, "--token=") || strings.HasPrefix(arg, "-token="):
			_, _ = fmt.Fprintln(stderr, "error: --token flag is forbidden to prevent leaking secrets in argv; pass --token-stdin or --token-env=VAR instead")
			return 2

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
				_, _ = fmt.Fprintf(stderr, "error: unknown flag %q for intel ad-library set-token\n", strings.SplitN(arg, "=", 2)[0])
			} else {
				_, _ = fmt.Fprintln(stderr, "error: positional arguments are not allowed; pipe the token via --token-stdin or set --token-env=VAR")
			}
			return 2
		}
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
	obs.DefaultRegistry().Register(rawToken)

	kekProvider, err := resolveKEKProvider(kekFile, secrets.EnvKEKVar, env, true)
	if err != nil {
		writeKEKError(stderr, "intel ad-library set-token", err)
		return 2
	}
	if err := validateKEKProvider(ctx, kekProvider); err != nil {
		writeKEKError(stderr, "intel ad-library set-token", err)
		return 2
	}

	db, err := openAndMigrateCLIDB(ctx, dbPath, env)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: open db: %s\n", reg.RedactString(err.Error()))
		return 1
	}
	defer func() { _ = db.Close() }()

	vault := secrets.NewVault(db, secrets.NewEnvelope(kekProvider), clock.Real{})
	tokenBytes := []byte(rawToken)
	defer clear(tokenBytes)

	if err := vault.Put(ctx, intel.VaultKeyAdLibraryToken, tokenBytes); err != nil {
		_, _ = fmt.Fprintf(stderr, "error: seal ad library token: %s\n", reg.RedactString(err.Error()))
		return 1
	}

	b, err := json.Marshal(map[string]any{
		"status":    "sealed",
		"vault_key": "vault:" + intel.VaultKeyAdLibraryToken,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: marshal output: %s\n", reg.RedactString(err.Error()))
		return 1
	}
	_, _ = fmt.Fprintln(stdout, reg.RedactString(string(b)))
	return 0
}
