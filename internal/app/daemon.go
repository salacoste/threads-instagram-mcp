package app

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/transport"
)

const (
	vaultKeyConfirmState = "confirm_state_key"
	vaultKeyConfirmCSRF  = "approval_csrf_key"
	vaultKeyCodePepper   = "confirm_code_pepper"
)

func writeDaemonHelp(w io.Writer) {
	_, _ = fmt.Fprintln(w, "usage: threads-instagram-mcp daemon token [--rotate] [--db=URL] [--db-path=PATH] [--kek-file=PATH] [--help|-h]")
}

func runDaemon(ctx context.Context, args []string, env map[string]string, stdout, stderr io.Writer) int {
	if len(args) > 0 && isHelpFlag(args[0]) {
		writeDaemonHelp(stdout)
		return 0
	}
	if len(args) == 0 || args[0] != "token" {
		_, _ = fmt.Fprintln(stderr, "usage: threads-instagram-mcp daemon token [--rotate] [--db-path=...] [--kek-file=...]")
		return 2
	}
	return runDaemonToken(ctx, args[1:], env, stdout, stderr)
}

func runDaemonToken(ctx context.Context, args []string, env map[string]string, stdout, stderr io.Writer) int {
	var (
		rotate  bool
		dbPath  string
		kekFile string
	)

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if isHelpFlag(arg) {
			writeDaemonHelp(stdout)
			return 0
		}
		switch {
		case arg == "--rotate" || arg == "-rotate":
			rotate = true
		case strings.HasPrefix(arg, "--rotate="):
			b, ok := parseSimpleBool(strings.TrimPrefix(arg, "--rotate="))
			if !ok {
				_, _ = fmt.Fprintf(stderr, "error: invalid boolean for --rotate: %q\n", arg)
				return 2
			}
			rotate = b
		case strings.HasPrefix(arg, "-rotate="):
			b, ok := parseSimpleBool(strings.TrimPrefix(arg, "-rotate="))
			if !ok {
				_, _ = fmt.Fprintf(stderr, "error: invalid boolean for -rotate: %q\n", arg)
				return 2
			}
			rotate = b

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
			_, _ = fmt.Fprintf(stderr, "error: unknown flag or argument %q for daemon token\n", arg)
			return 2
		}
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
	var tok string
	if rotate {
		tok, err = transport.RotateDaemonToken(ctx, vault, obs.DefaultRegistry())
	} else {
		tok, err = transport.LoadOrCreateDaemonToken(ctx, vault, obs.DefaultRegistry())
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: daemon token: %v\n", err)
		return 1
	}

	_, _ = fmt.Fprintln(stdout, tok)
	return 0
}

func parseSimpleBool(raw string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true":
		return true, true
	case "0", "false":
		return false, true
	default:
		return false, false
	}
}

func loadOrCreateVaultKey(ctx context.Context, vault *secrets.Vault, name string, reg *obs.SecretRegistry) ([]byte, error) {
	if vault == nil {
		return nil, errors.New("app: nil vault")
	}
	raw, err := vault.Get(ctx, name)
	if err == nil && len(raw) == 32 {
		return raw, nil
	}
	if err != nil && !errors.Is(err, secrets.ErrNotFound) {
		return nil, fmt.Errorf("app: load vault key %q: %w", name, err)
	}

	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return nil, fmt.Errorf("app: generate vault key %q: %w", name, err)
	}
	if err := vault.Put(ctx, name, buf); err != nil {
		clear(buf)
		return nil, fmt.Errorf("app: store vault key %q: %w", name, err)
	}
	if reg != nil {
		reg.Register(string(buf))
	}
	return buf, nil
}
