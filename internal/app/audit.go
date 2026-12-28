package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

type auditVerifyResult struct {
	OK          bool  `json:"ok"`
	Entries     int   `json:"entries"`
	FirstBadSeq int64 `json:"first_bad_seq,omitempty"`
}

func runAudit(ctx context.Context, args []string, env map[string]string, stdout, stderr io.Writer) int {
	if len(args) > 0 && isHelpFlag(args[0]) {
		writeAuditVerifyHelp(stdout)
		return 0
	}
	if len(args) == 0 || args[0] != "verify" {
		_, _ = fmt.Fprintln(stderr, "usage: threads-instagram-mcp audit verify [--db-path=PATH | --db=PATH]")
		return 2
	}
	return runAuditVerify(ctx, args[1:], env, stdout, stderr)
}

func writeAuditVerifyHelp(w io.Writer) {
	_, _ = fmt.Fprintln(w, "usage: threads-instagram-mcp audit verify [--db-path=PATH | --db=PATH] [--help|-h]")
	_, _ = fmt.Fprintln(w, "Exit codes: 0 chain intact, 1 chain tampered/broken, 2 usage or DB error")
}

func runAuditVerify(ctx context.Context, args []string, env map[string]string, stdout, stderr io.Writer) int {
	var dbPath string

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if isHelpFlag(arg) {
			writeAuditVerifyHelp(stdout)
			return 0
		}
		if val, nextIdx, matched, err := matchValueFlag(args, i, "db-path", "db"); matched {
			if err != nil {
				_, _ = fmt.Fprintf(stderr, "audit verify: %v\n", err)
				return 2
			}
			dbPath = val
			i = nextIdx
			continue
		}
		_, _ = fmt.Fprintf(stderr, "audit verify: unknown flag or argument %q\n", arg)
		return 2
	}

	resolved := resolveCLIDBPath(dbPath, env)
	dsn := resolved
	if resolved != ":memory:" && !strings.HasPrefix(resolved, "file:") {
		info, err := os.Stat(resolved)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "audit verify: open db: %v\n", err)
			return 2
		}
		if info == nil || info.IsDir() {
			_, _ = fmt.Fprintf(stderr, "audit verify: open db: %q is a directory\n", resolved)
			return 2
		}
		absPath, err := filepath.Abs(resolved)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "audit verify: resolve db path: %v\n", err)
			return 2
		}
		u := url.URL{
			Scheme:   "file",
			Path:     filepath.ToSlash(absPath),
			RawQuery: "mode=ro",
		}
		dsn = u.String()
	}

	db, err := store.Open(ctx, dsn)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "audit verify: open db: %v\n", err)
		return 2
	}
	defer func() { _ = db.Close() }()

	entries, firstBad, err := audit.Verify(ctx, db)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "audit verify: %v\n", err)
		return 2
	}

	if firstBad != 0 {
		out := auditVerifyResult{
			OK:          false,
			Entries:     entries,
			FirstBadSeq: firstBad,
		}
		if err := writeJSONLine(stdout, out); err != nil {
			_, _ = fmt.Fprintf(stderr, "audit verify: marshal result: %v\n", err)
			return 2
		}
		_, _ = fmt.Fprintf(stderr, "audit chain broken: first bad entry seq=%d\n", firstBad)
		return 1
	}

	out := auditVerifyResult{
		OK:      true,
		Entries: entries,
	}
	if err := writeJSONLine(stdout, out); err != nil {
		_, _ = fmt.Fprintf(stderr, "audit verify: marshal result: %v\n", err)
		return 2
	}
	return 0
}

func isHelpFlag(arg string) bool {
	return arg == "--help" || arg == "-help" || arg == "-h"
}

func matchValueFlag(args []string, idx int, names ...string) (val string, nextIdx int, matched bool, err error) {
	arg := args[idx]
	for _, name := range names {
		if arg == "--"+name || arg == "-"+name {
			if idx+1 >= len(args) {
				return "", idx, true, fmt.Errorf("missing value for --%s", name)
			}
			return args[idx+1], idx + 1, true, nil
		}
		if strings.HasPrefix(arg, "--"+name+"=") {
			return strings.TrimPrefix(arg, "--"+name+"="), idx, true, nil
		}
		if strings.HasPrefix(arg, "-"+name+"=") {
			return strings.TrimPrefix(arg, "-"+name+"="), idx, true, nil
		}
	}
	return "", idx, false, nil
}

func writeJSONLine(w io.Writer, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, string(b))
	return err
}
