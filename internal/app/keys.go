package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/config"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	envNewKEKVar = "THREADS_INSTAGRAM_MCP_NEW_KEK"
)

type keysRotateSummary struct {
	Tokens     int    `json:"tokens"`
	MetaApps   int    `json:"meta_apps"`
	VaultItems int    `json:"vault_items"`
	Rows       int    `json:"rows"`
	OldKEKID   string `json:"old_kek_id"`
	NewKEKID   string `json:"new_kek_id"`
}

func writeKeysHelp(w io.Writer) {
	_, _ = fmt.Fprintln(w, "usage: threads-instagram-mcp keys rotate [--db=URL] [--db-path=PATH] [--old-kek-file=PATH] [--new-kek-file=PATH] [--help|-h]")
}

func runKeys(ctx context.Context, args []string, env map[string]string, stdout, stderr io.Writer) int {
	if len(args) > 0 && isHelpFlag(args[0]) {
		writeKeysHelp(stdout)
		return 0
	}
	if len(args) == 0 || args[0] != "rotate" {
		_, _ = fmt.Fprintln(stderr, "usage: threads-instagram-mcp keys rotate [--db-path=...] [--old-kek-file=...] [--new-kek-file=...]")
		return 2
	}
	return runKeysRotate(ctx, args[1:], env, stdout, stderr)
}

func runKeysRotate(ctx context.Context, args []string, env map[string]string, stdout, stderr io.Writer) int {
	var (
		dbPath     string
		oldKEKFile string
		newKEKFile string
	)

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if isHelpFlag(arg) {
			writeKeysHelp(stdout)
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

		case arg == "--old-kek-file" || arg == "-old-kek-file":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "error: missing value for --old-kek-file")
				return 2
			}
			i++
			oldKEKFile = args[i]
		case strings.HasPrefix(arg, "--old-kek-file="):
			oldKEKFile = strings.TrimPrefix(arg, "--old-kek-file=")
		case strings.HasPrefix(arg, "-old-kek-file="):
			oldKEKFile = strings.TrimPrefix(arg, "-old-kek-file=")

		case arg == "--new-kek-file" || arg == "-new-kek-file":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "error: missing value for --new-kek-file")
				return 2
			}
			i++
			newKEKFile = args[i]
		case strings.HasPrefix(arg, "--new-kek-file="):
			newKEKFile = strings.TrimPrefix(arg, "--new-kek-file=")
		case strings.HasPrefix(arg, "-new-kek-file="):
			newKEKFile = strings.TrimPrefix(arg, "-new-kek-file=")

		default:
			_, _ = fmt.Fprintf(stderr, "error: unknown flag or argument %q for keys rotate\n", arg)
			return 2
		}
	}

	oldKEK, err := resolveKEKProvider(oldKEKFile, secrets.EnvKEKVar, env, true)
	if err != nil {
		writeKEKError(stderr, "old KEK", err)
		return 2
	}
	if err := validateKEKProvider(ctx, oldKEK); err != nil {
		writeKEKError(stderr, "old KEK", err)
		return 2
	}

	newKEK, err := resolveKEKProvider(newKEKFile, envNewKEKVar, env, false)
	if err != nil {
		writeKEKError(stderr, "new KEK", err)
		return 2
	}
	if err := validateKEKProvider(ctx, newKEK); err != nil {
		writeKEKError(stderr, "new KEK", err)
		return 2
	}

	db, err := openAndMigrateCLIDB(ctx, dbPath, env)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: open db: %v\n", err)
		return 1
	}
	defer func() { _ = db.Close() }()

	report, err := accounts.Rotate(ctx, db, oldKEK, newKEK)
	if err != nil {
		var appErr *errs.Error
		if errors.As(err, &appErr) && appErr.Code == errs.CodeKEKUnavailable {
			writeKEKError(stderr, "rotate", appErr)
			return 2
		}
		_, _ = fmt.Fprintf(stderr, "error: keys rotate failed: %v\n", err)
		return 1
	}

	auditLog := audit.NewLog(db)
	if _, err := auditLog.Append(ctx, audit.Entry{
		PrincipalID: "local",
		Actor:       "cli",
		Action:      audit.ActKeysRotate,
		Target:      "kek",
		Detail: map[string]any{
			"old_kek_id":  report.OldKEKID,
			"new_kek_id":  report.NewKEKID,
			"rewrapped":   report.Rows,
			"tokens":      report.ByTable["tokens"],
			"meta_apps":   report.ByTable["meta_apps"],
			"vault_items": report.ByTable["vault_items"],
		},
	}); err != nil {
		_, _ = fmt.Fprintf(stderr, "error: audit log append: %v\n", err)
		return 1
	}

	out := keysRotateSummary{
		Tokens:     report.ByTable["tokens"],
		MetaApps:   report.ByTable["meta_apps"],
		VaultItems: report.ByTable["vault_items"],
		Rows:       report.Rows,
		OldKEKID:   report.OldKEKID,
		NewKEKID:   report.NewKEKID,
	}
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: marshal rotate summary: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintln(stdout, string(b))
	return 0
}

// resolveKEKProvider builds a secrets.KEKProvider from an explicit file path, an environment variable
// in env, or (when allowChain is true) the default KEKChain (keyring -> env).
// Raw key values are never included in returned errors.
func resolveKEKProvider(filePath, envVar string, env map[string]string, allowChain bool) (secrets.KEKProvider, error) {
	if strings.TrimSpace(filePath) != "" {
		return secrets.FileKEK(strings.TrimSpace(filePath)), nil
	}
	if val := strings.TrimSpace(env[envVar]); val != "" {
		key, err := decodeBase64KEKValue(val)
		if err != nil {
			return nil, errs.New(
				errs.CodeKEKUnavailable,
				fmt.Sprintf("invalid KEK in %s: must be base64-encoded 32 bytes", envVar),
				errs.WithHint(fmt.Sprintf("set %s to base64-encoded 32 random bytes", envVar)),
			)
		}
		p := secrets.StaticKEK("", key)
		clear(key)
		return p, nil
	}
	if allowChain {
		return secrets.KEKChain(secrets.KeyringKEK(), secrets.EnvKEK()), nil
	}
	return nil, errs.New(
		errs.CodeKEKUnavailable,
		fmt.Sprintf("new KEK not provided: set %s or pass --new-kek-file", envVar),
		errs.WithHint(fmt.Sprintf("set %s to base64-encoded 32 random bytes or pass --new-kek-file=<path> (chmod 0600)", envVar)),
	)
}

func validateKEKProvider(ctx context.Context, p secrets.KEKProvider) error {
	_, key, err := p.KEK(ctx)
	if err != nil {
		return err
	}
	clear(key)
	return nil
}

func decodeBase64KEKValue(s string) ([]byte, error) {
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return nil, errors.New("invalid base64")
	}
	if len(decoded) != secrets.KEKSize {
		clear(decoded)
		return nil, errors.New("invalid KEK length")
	}
	return decoded, nil
}

func writeKEKError(w io.Writer, label string, err error) {
	var appErr *errs.Error
	if errors.As(err, &appErr) {
		if appErr.Hint != "" {
			_, _ = fmt.Fprintf(w, "kek error (%s): %s (%s)\n", label, appErr.Error(), appErr.Hint)
			return
		}
		_, _ = fmt.Fprintf(w, "kek error (%s): %s\n", label, appErr.Error())
		return
	}
	_, _ = fmt.Fprintf(w, "kek error (%s): %v\n", label, err)
}

func resolveCLIDBPath(flagPath string, env map[string]string) string {
	dbPath := strings.TrimSpace(flagPath)
	if dbPath == "" {
		dbPath = strings.TrimSpace(env[config.EnvPrefix+"DB"])
	}
	if dbPath == "" {
		dbPath = strings.TrimSpace(env[config.EnvPrefix+"DB_PATH"])
	}
	if dbPath == "" {
		if home := strings.TrimSpace(env["HOME"]); home != "" {
			dbPath = filepath.Join(home, ".threads-instagram-mcp", "data.db")
		} else {
			dbPath = ":memory:"
		}
	}
	return dbPath
}

func openAndMigrateCLIDB(ctx context.Context, flagPath string, env map[string]string) (*store.DB, error) {
	dbPath := resolveCLIDBPath(flagPath, env)
	parsed, err := config.ParseDBURL(dbPath)
	if err != nil {
		return nil, err
	}
	if parsed.Scheme == "sqlite" && parsed.Path != "" && parsed.Path != ":memory:" && !strings.HasPrefix(parsed.Path, "file:") {
		if err := os.MkdirAll(filepath.Dir(parsed.Path), 0o750); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
	}
	db, err := store.Open(ctx, dbPath)
	if err != nil {
		return nil, err
	}
	if err := store.Migrate(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}
