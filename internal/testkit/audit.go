package testkit

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// DropAuditTriggers drops all triggers on audit_log so tamper tests can simulate
// a direct-file or DBA attacker bypassing append-only triggers on either SQLite or Postgres.
func DropAuditTriggers(t testing.TB, db *store.DB) {
	t.Helper()
	if db == nil {
		t.Fatal("testkit.DropAuditTriggers: db is nil")
	}
	ctx := context.Background()

	if db.Dialect() == "postgres" {
		rows, err := db.SQL().QueryContext(ctx, `
			SELECT tgname FROM pg_trigger
			WHERE tgrelid = 'audit_log'::regclass AND NOT tgisinternal`)
		if err != nil {
			t.Fatalf("testkit.DropAuditTriggers: querying postgres audit_log triggers: %v", err)
		}
		var names []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				_ = rows.Close()
				t.Fatalf("testkit.DropAuditTriggers: scanning trigger name: %v", err)
			}
			names = append(names, name)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			t.Fatalf("testkit.DropAuditTriggers: iterating triggers: %v", err)
		}
		if err := rows.Close(); err != nil {
			t.Fatalf("testkit.DropAuditTriggers: closing rows: %v", err)
		}
		for _, name := range names {
			quoted := `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
			if _, err := db.SQL().ExecContext(ctx, fmt.Sprintf("DROP TRIGGER IF EXISTS %s ON audit_log", quoted)); err != nil {
				t.Fatalf("testkit.DropAuditTriggers: dropping postgres trigger %q: %v", name, err)
			}
		}
		return
	}

	rows, err := db.SQL().QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'trigger' AND tbl_name = 'audit_log'`)
	if err != nil {
		t.Fatalf("testkit.DropAuditTriggers: querying audit_log triggers: %v", err)
	}
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			_ = rows.Close()
			t.Fatalf("testkit.DropAuditTriggers: scanning trigger name: %v", err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		t.Fatalf("testkit.DropAuditTriggers: iterating triggers: %v", err)
	}
	if err := rows.Close(); err != nil {
		t.Fatalf("testkit.DropAuditTriggers: closing rows: %v", err)
	}
	for _, name := range names {
		quoted := `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
		if _, err := db.SQL().ExecContext(ctx, fmt.Sprintf("DROP TRIGGER IF EXISTS %s", quoted)); err != nil {
			t.Fatalf("testkit.DropAuditTriggers: dropping trigger %q: %v", name, err)
		}
	}
}
