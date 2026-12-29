package store_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// Tables of architecture section 8.1 (phase 1) plus Wave 8A tables (drafts, inbox_handled, analytics_snapshots),
// Wave 9 tables (ig_autodm_rules, ig_autodm_deliveries), Wave 10 tables (competitor_watchlists, competitor_snapshots, inspiration_items),
// Wave 10 tables (competitor_watchlists, competitor_snapshots, inspiration_items),
// Wave 11 tables (8 CRM DM flow/lead/outbox tables in 0018 + trend_radars in 0019),
// and Wave 12 tables (studio_review_links in 0020).
var section81Tables = []string{
	"accounts", "analytics_snapshots", "approval_codes", "approval_links", "audit_log",
	"competitor_snapshots", "competitor_watchlists",
	"crm_contact_tags", "crm_contacts", "crm_webhook_outbox",
	"dm_account_pacing", "dm_flow_versions", "dm_flows", "dm_private_reply_claims", "dm_sessions",
	"drafts",
	"ig_autodm_deliveries", "ig_autodm_rules", "inbox_handled", "inbox_items", "inspiration_items",
	"jobs", "meta_apps",
	"oauth_clients", "oauth_codes", "oauth_tokens", "operation_events", "operations", "principals",
	"quota_ledger", "quota_snapshots", "staged_media", "studio_review_links", "tokens", "trend_radars", "webhook_events",
}

func userTables(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.QueryContext(context.Background(),
		`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		t.Fatalf("listing tables: %v", err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return names
}

func columns(t *testing.T, db *sql.DB, table string) []string {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), `SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		t.Fatalf("table_info(%s): %v", table, err)
	}
	defer rows.Close()
	var cols []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		cols = append(cols, n)
	}
	return cols
}

// T-01-08-1
// FR-007 AC1
func TestMigrate_EmptyDBAndIdempotent(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "empty.db"))
	if err != nil {
		t.Fatalf("Open() = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if before := userTables(t, db.SQL()); slices.ContainsFunc(before, func(n string) bool { return slices.Contains(section81Tables, n) }) {
		t.Fatalf("Open() on an empty file already created tables: %v", before)
	}

	if err := store.Migrate(ctx, db); err != nil {
		t.Fatalf("Migrate() on an empty database = %v", err)
	}
	first := userTables(t, db.SQL())
	for _, want := range section81Tables {
		if !slices.Contains(first, want) {
			t.Errorf("table %q missing after Migrate(); have %v", want, first)
		}
	}

	if err := store.Migrate(ctx, db); err != nil {
		t.Fatalf("second Migrate() = %v, want a no-op without error", err)
	}
	if second := userTables(t, db.SQL()); !slices.Equal(first, second) {
		t.Fatalf("second Migrate() changed the schema: before %v, after %v", first, second)
	}

	t.Run("operations-columns", func(t *testing.T) {
		got := columns(t, db.SQL(), "operations")
		for _, want := range []string{
			"id", "principal_id", "account_id", "kind", "phase", "intent_json", "payload_digest", "preview_text",
			"confirm_channel", "approved_by", "approved_at", "expires_at", "scheduled_at", "container_ids_json",
			"media_id", "permalink", "error_json", "attempts", "version", "created_at", "updated_at",
		} {
			if !slices.Contains(got, want) {
				t.Errorf("operations has no column %q; columns: %v", want, got)
			}
		}
	})

	t.Run("operation-events-columns", func(t *testing.T) {
		got := columns(t, db.SQL(), "operation_events")
		for _, want := range []string{"id", "op_id", "at", "from_phase", "to_phase", "actor", "detail_json"} {
			if !slices.Contains(got, want) {
				t.Errorf("operation_events has no column %q; columns: %v", want, got)
			}
		}
	})

	t.Run("wave9-schema-additions", func(t *testing.T) {
		if got := columns(t, db.SQL(), "oauth_tokens"); !slices.Contains(got, "rotated_at") || !slices.Contains(got, "revoked_reason") {
			t.Errorf("oauth_tokens missing Wave 9 refresh family columns (rotated_at, revoked_reason); columns: %v", got)
		}
		if got := columns(t, db.SQL(), "ig_autodm_rules"); !slices.Contains(got, "match_mode") || !slices.Contains(got, "dm_templates_json") {
			t.Errorf("ig_autodm_rules missing expected columns; columns: %v", got)
		}
		if got := columns(t, db.SQL(), "ig_autodm_deliveries"); !slices.Contains(got, "webhook_event_id") || !slices.Contains(got, "commenter_id") {
			t.Errorf("ig_autodm_deliveries missing expected columns; columns: %v", got)
		}
	})

	t.Run("wave10-competitor-intel-tables", func(t *testing.T) {
		if got := columns(t, db.SQL(), "competitor_watchlists"); !slices.Contains(got, "principal_id") || !slices.Contains(got, "target_username") || !slices.Contains(got, "cadence_hours") {
			t.Errorf("competitor_watchlists missing expected columns; columns: %v", got)
		}
		if got := columns(t, db.SQL(), "competitor_snapshots"); !slices.Contains(got, "metrics_json") || !slices.Contains(got, "profile_text_json") || !slices.Contains(got, "text_scrubbed_at") {
			t.Errorf("competitor_snapshots missing expected columns; columns: %v", got)
		}
		if got := columns(t, db.SQL(), "inspiration_items"); !slices.Contains(got, "principal_id") || !slices.Contains(got, "oembed_enriched") || !slices.Contains(got, "pinned") {
			t.Errorf("inspiration_items missing expected columns; columns: %v", got)
		}
	})

	t.Run("wave11-crm-and-radar-tables", func(t *testing.T) {
		for tbl, wantCols := range map[string][]string{
			"dm_flows":                {"id", "principal_id", "account_id", "trigger_kind", "current_version", "hourly_cap"},
			"dm_flow_versions":        {"flow_id", "version", "principal_id", "entry_node_id", "dag_json"},
			"crm_contacts":            {"id", "principal_id", "account_id", "igsid", "email_ct", "email_hmac", "kek_id"},
			"crm_contact_tags":        {"contact_id", "principal_id", "tag"},
			"dm_private_reply_claims": {"account_id", "comment_id", "principal_id", "webhook_event_id", "owner_kind"},
			"dm_sessions":             {"id", "principal_id", "flow_id", "flow_version", "contact_id", "status", "version", "vars_ct"},
			"dm_account_pacing":       {"account_id", "hour_bucket", "hour_count", "last_sent_at"},
			"crm_webhook_outbox":      {"id", "principal_id", "idempotency_key", "url", "payload_ct", "status"},
			"trend_radars":            {"id", "principal_id", "account_id", "platform", "kind", "query", "last_items_json"},
		} {
			got := columns(t, db.SQL(), tbl)
			for _, c := range wantCols {
				if !slices.Contains(got, c) {
					t.Errorf("%s missing expected column %q; columns: %v", tbl, c, got)
				}
			}
		}
	})

	t.Run("wave12-studio-review-links-table", func(t *testing.T) {
		got := columns(t, db.SQL(), "studio_review_links")
		for _, want := range []string{
			"id", "principal_id", "token_hash", "op_ids_json", "label",
			"allow_approve", "allow_request_changes", "expires_at", "revoked_at", "created_at",
		} {
			if !slices.Contains(got, want) {
				t.Errorf("studio_review_links missing expected column %q; columns: %v", want, got)
			}
		}
	})
}

func userTablesForDialect(t *testing.T, db *store.DB) []string {
	t.Helper()
	q := `SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name`
	if db.Dialect() == "postgres" {
		q = `SELECT tablename FROM pg_tables WHERE schemaname = current_schema() ORDER BY tablename`
	}
	rows, err := db.SQL().QueryContext(context.Background(), q)
	if err != nil {
		t.Fatalf("listing tables (%s): %v", db.Dialect(), err)
	}
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return names
}

func gooseVersion(t *testing.T, db *store.DB) int64 {
	t.Helper()
	q := `SELECT COALESCE(MAX(version_id), 0) FROM goose_db_version WHERE is_applied = 1`
	if db.Dialect() == "postgres" {
		q = `SELECT COALESCE(MAX(version_id), 0) FROM goose_db_version WHERE is_applied = TRUE`
	}
	var v int64
	if err := db.SQL().QueryRowContext(context.Background(), q).Scan(&v); err != nil {
		t.Fatalf("goose version (%s): %v", db.Dialect(), err)
	}
	return v
}

// T-18-02-1
// FR-120 AC1
func TestMigrate_AllTablesAndIdempotent(t *testing.T) {
	ctx := context.Background()
	dbURL := testkit.DBURL(t)
	db, err := store.Open(ctx, dbURL)
	if err != nil {
		t.Fatalf("Open(%q) = %v", dbURL, err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if wantDialect := testkit.Dialect(); db.Dialect() != wantDialect {
		t.Fatalf("db.Dialect() = %q, want %q", db.Dialect(), wantDialect)
	}

	if before := userTablesForDialect(t, db); slices.ContainsFunc(before, func(n string) bool { return slices.Contains(section81Tables, n) }) {
		t.Fatalf("Open() on an empty %s database already created tables: %v", db.Dialect(), before)
	}

	if err := store.Migrate(ctx, db); err != nil {
		t.Fatalf("first Migrate(%s) = %v", db.Dialect(), err)
	}
	first := userTablesForDialect(t, db)
	for _, want := range section81Tables {
		if !slices.Contains(first, want) {
			t.Errorf("table %q missing after Migrate(%s); have %v", want, db.Dialect(), first)
		}
	}

	const expectedGooseVersion = 20
	ver1 := gooseVersion(t, db)
	if ver1 != expectedGooseVersion {
		t.Fatalf("goose version (%s) = %d, want %d", db.Dialect(), ver1, expectedGooseVersion)
	}

	if err := store.Migrate(ctx, db); err != nil {
		t.Fatalf("second Migrate(%s) = %v, want no-op", db.Dialect(), err)
	}
	second := userTablesForDialect(t, db)
	if !slices.Equal(first, second) {
		t.Fatalf("second Migrate(%s) changed schema: before %v, after %v", db.Dialect(), first, second)
	}
	if ver2 := gooseVersion(t, db); ver2 != ver1 {
		t.Fatalf("second Migrate(%s) changed goose version: before %d, after %d", db.Dialect(), ver1, ver2)
	}
}

// T-01-08-2
// FR-007 AC1
func TestMigrate_PragmasWALBusyTimeout(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "pragmas.db"))
	if err != nil {
		t.Fatalf("Open(sqlite) = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := store.Migrate(ctx, db); err != nil {
		t.Fatalf("Migrate(sqlite) = %v", err)
	}

	// busy_timeout and foreign_keys are per-connection settings: check several
	// connections held open at the same time, not just whichever the pool returns.
	const conns = 4
	var held []*sql.Conn
	for i := 0; i < conns; i++ {
		c, err := db.SQL().Conn(ctx)
		if err != nil {
			t.Fatalf("Conn() #%d = %v", i, err)
		}
		held = append(held, c)
	}
	t.Cleanup(func() {
		for _, c := range held {
			_ = c.Close()
		}
	})

	for i, c := range held {
		var mode string
		if err := c.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&mode); err != nil {
			t.Fatalf("conn %d journal_mode: %v", i, err)
		}
		if mode != "wal" {
			t.Errorf("conn %d journal_mode = %q, want wal", i, mode)
		}
		var timeout int
		if err := c.QueryRowContext(ctx, `PRAGMA busy_timeout`).Scan(&timeout); err != nil {
			t.Fatalf("conn %d busy_timeout: %v", i, err)
		}
		if timeout != 5000 {
			t.Errorf("conn %d busy_timeout = %d, want 5000", i, timeout)
		}
		var fk int
		if err := c.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil {
			t.Fatalf("conn %d foreign_keys: %v", i, err)
		}
		if fk != 1 {
			t.Errorf("conn %d foreign_keys = %d, want 1", i, fk)
		}
	}
}
