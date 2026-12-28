package app

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
)

type breakerResetResult struct {
	OK        bool   `json:"ok"`
	AccountID string `json:"account_id"`
	ResetAt   string `json:"reset_at"`
}

func runBreaker(ctx context.Context, args []string, env map[string]string, stdout, stderr io.Writer) int {
	if len(args) > 0 && isHelpFlag(args[0]) {
		writeBreakerResetHelp(stdout)
		return 0
	}
	if len(args) == 0 || args[0] != "reset" {
		_, _ = fmt.Fprintln(stderr, "usage: threads-instagram-mcp breaker reset --account=<id|handle> [--reason=...] [--principal=local] [--db-path=...]")
		return 2
	}
	return runBreakerReset(ctx, args[1:], env, stdout, stderr)
}

func writeBreakerResetHelp(w io.Writer) {
	_, _ = fmt.Fprintln(w, "usage: threads-instagram-mcp breaker reset --account=<id|handle> [--reason=...] [--principal=local] [--db-path=...] [--db=...] [--help|-h]")
	_, _ = fmt.Fprintln(w, "Human-only CLI reset of the per-account write circuit breaker.")
}

func runBreakerReset(ctx context.Context, args []string, env map[string]string, stdout, stderr io.Writer) int {
	var (
		accountArg string
		reason     string
		principal  = "local"
		dbPath     string
	)

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if isHelpFlag(arg) {
			writeBreakerResetHelp(stdout)
			return 0
		}
		if val, nextIdx, matched, err := matchValueFlag(args, i, "account"); matched {
			if err != nil {
				_, _ = fmt.Fprintf(stderr, "breaker reset: %v\n", err)
				return 2
			}
			accountArg = val
			i = nextIdx
			continue
		}
		if val, nextIdx, matched, err := matchValueFlag(args, i, "reason"); matched {
			if err != nil {
				_, _ = fmt.Fprintf(stderr, "breaker reset: %v\n", err)
				return 2
			}
			reason = val
			i = nextIdx
			continue
		}
		if val, nextIdx, matched, err := matchValueFlag(args, i, "principal"); matched {
			if err != nil {
				_, _ = fmt.Fprintf(stderr, "breaker reset: %v\n", err)
				return 2
			}
			principal = val
			i = nextIdx
			continue
		}
		if val, nextIdx, matched, err := matchValueFlag(args, i, "db-path", "db"); matched {
			if err != nil {
				_, _ = fmt.Fprintf(stderr, "breaker reset: %v\n", err)
				return 2
			}
			dbPath = val
			i = nextIdx
			continue
		}
		_, _ = fmt.Fprintf(stderr, "breaker reset: unknown flag or argument %q\n", arg)
		return 2
	}

	accountArg = strings.TrimSpace(accountArg)
	if accountArg == "" {
		_, _ = fmt.Fprintln(stderr, "breaker reset: --account is required")
		return 2
	}

	db, err := openAndMigrateCLIDB(ctx, dbPath, env)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "breaker reset: open db: %v\n", err)
		return 1
	}
	defer func() { _ = db.Close() }()

	clk := clock.Real{}
	accountID := accountArg
	registry := accounts.NewRegistry(db, nil, clk, nil)
	ref, err := registry.Resolve(ctx, principal, accountArg)
	if err == nil {
		accountID = ref.ID
	} else if appErr, ok := errs.As(err); !ok || appErr == nil || appErr.Code != errs.CodeNotFound {
		_, _ = fmt.Fprintf(stderr, "breaker reset: resolve account: %v\n", err)
		return 1
	}

	ledger := quota.NewLedger(db, clk, nil, quota.DefaultLimits)
	auditLog := audit.NewLog(db, audit.WithClock(clk))
	breaker := quota.NewBreaker(db, ledger, clk, auditLog, quota.BreakerConfig{})

	if err := breaker.Reset(ctx, accountID, "cli:owner", reason); err != nil {
		_, _ = fmt.Fprintf(stderr, "breaker reset: %v\n", err)
		return 1
	}

	resetAt := clk.Now().UTC()
	if st, err := breaker.Status(ctx, accountID, domain.BucketPosts); err == nil && !st.LastResetAt.IsZero() {
		resetAt = st.LastResetAt.UTC()
	}

	out := breakerResetResult{
		OK:        true,
		AccountID: accountID,
		ResetAt:   resetAt.Format(time.RFC3339Nano),
	}
	if err := writeJSONLine(stdout, out); err != nil {
		_, _ = fmt.Fprintf(stderr, "breaker reset: marshal result: %v\n", err)
		return 1
	}
	return 0
}
