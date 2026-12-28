package store

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
)

func openTestStore(t *testing.T) *DB {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "redaction.db")
	db, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("store.Close: %v", err)
		}
	})
	if err := Migrate(ctx, db); err != nil {
		t.Fatalf("store.Migrate: %v", err)
	}
	return db
}

// T-03-02-5
// FR-011 AC1
func TestStore_DetailJSONRedactedOnWrite(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)

	// Register synthetic marker secrets in the default registry (matching testkit.MarkerSecrets values).
	markers := []string{
		"MARKER_META_TOKEN_1a2b3c4d",
		"MARKER_META_TOKEN_B_2b3c4d5e",
		"MARKER_APP_SECRET_3c4d5e6f",
		"MARKER_MCP_TOKEN_4d5e6f70",
		"MARKER_APPROVAL_CODE_5e6f7081",
		"MARKER_HMAC_KEY_6f708192",
		"MARKER_PEPPER_708192a3",
	}
	for _, m := range markers {
		obs.DefaultRegistry().Register(m)
	}

	assertNoLeak := func(label, raw string) {
		t.Helper()
		for _, m := range markers {
			if strings.Contains(raw, m) {
				t.Errorf("%s: leaked marker %q in %s", label, m, raw)
			}
		}
		for _, unreg := range []string{"unreg_url_tok", "unreg_url_cs"} {
			if strings.Contains(raw, unreg) {
				t.Errorf("%s: leaked URL secret %q in %s", label, unreg, raw)
			}
		}
		if !strings.Contains(raw, obs.RedactedValue) {
			t.Errorf("%s: expected %q in %s", label, obs.RedactedValue, raw)
		}
	}

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	// 1. operations.error_json on Insert
	insertErrJSON := `{"token":"` + markers[0] + `","note":"failed with ` + markers[2] + `","url":"https://graph.threads.net/me?access_token=unreg_url_tok","reason":"upstream"}`
	op := domain.Operation{
		ID:            "op_redact_1",
		PrincipalID:   "pr_1",
		AccountID:     "acc_1",
		Kind:          "post",
		Phase:         domain.PUBLISHING,
		Version:       1,
		IntentJSON:    `{"text":"hello"}`,
		PayloadDigest: "sha256:abc",
		PreviewText:   "hello",
		ErrorJSON:     insertErrJSON,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := db.Operations().Insert(ctx, op); err != nil {
		t.Fatalf("Operations.Insert: %v", err)
	}

	var rawOpErr string
	if err := db.SQL().QueryRowContext(ctx, `SELECT error_json FROM operations WHERE id = ?`, op.ID).Scan(&rawOpErr); err != nil {
		t.Fatalf("select operations.error_json (after Insert): %v", err)
	}
	assertNoLeak("operations.error_json(Insert)", rawOpErr)
	var parsedOpErr map[string]any
	if err := json.Unmarshal([]byte(rawOpErr), &parsedOpErr); err != nil {
		t.Fatalf("unmarshal operations.error_json: %v", err)
	}
	if parsedOpErr["reason"] != "upstream" {
		t.Errorf("operations.error_json reason = %v, want upstream", parsedOpErr["reason"])
	}

	// 2. operations.error_json and operation_events.detail_json on Transition
	transErrJSON := `{"token":"` + markers[1] + `","detail":"call failed for ` + markers[3] + `","reason":"rate_limited"}`
	if err := db.Operations().Transition(ctx, op.ID, domain.PUBLISHING, domain.FAILED, OpPatch{
		ApprovedBy: "pr_1",
		ErrorJSON:  transErrJSON,
	}); err != nil {
		t.Fatalf("Operations.Transition: %v", err)
	}

	if err := db.SQL().QueryRowContext(ctx, `SELECT error_json FROM operations WHERE id = ?`, op.ID).Scan(&rawOpErr); err != nil {
		t.Fatalf("select operations.error_json (after Transition): %v", err)
	}
	assertNoLeak("operations.error_json(Transition)", rawOpErr)

	var rawEventDetail string
	if err := db.SQL().QueryRowContext(ctx, `SELECT detail_json FROM operation_events WHERE op_id = ? ORDER BY id DESC LIMIT 1`, op.ID).Scan(&rawEventDetail); err != nil {
		t.Fatalf("select operation_events.detail_json: %v", err)
	}
	assertNoLeak("operation_events.detail_json(Transition)", rawEventDetail)

	// 3. Explicit operation_events write path
	evDetail := `{"token":"` + markers[4] + `","free_text":"code=` + markers[5] + `","keep":"ok"}`
	if err := insertOperationEvent(ctx, db.SQL(), op.ID, formatTime(now), string(domain.FAILED), string(domain.FAILED), "pr_1", evDetail); err != nil {
		t.Fatalf("insertOperationEvent: %v", err)
	}
	if err := db.SQL().QueryRowContext(ctx, `SELECT detail_json FROM operation_events WHERE op_id = ? ORDER BY id DESC LIMIT 1`, op.ID).Scan(&rawEventDetail); err != nil {
		t.Fatalf("select operation_events.detail_json (explicit): %v", err)
	}
	assertNoLeak("operation_events.detail_json(explicit)", rawEventDetail)
	var parsedEv map[string]any
	if err := json.Unmarshal([]byte(rawEventDetail), &parsedEv); err != nil {
		t.Fatalf("unmarshal operation_events.detail_json: %v", err)
	}
	if parsedEv["keep"] != "ok" {
		t.Errorf("operation_events.detail_json keep = %v, want ok", parsedEv["keep"])
	}

	// 4. audit_log.detail_json write path
	auditDetail := `{"token":"` + markers[0] + `","note":"secret ` + markers[6] + `","url":"https://graph.threads.net/oauth?client_secret=unreg_url_cs","action_ok":true}`
	if err := insertAuditLog(ctx, db.SQL(), formatTime(now), "pr_1", "pr_1", "publish", "acc_1", op.ID, auditDetail, strings.Repeat("0", 64), strings.Repeat("a", 64)); err != nil {
		t.Fatalf("insertAuditLog: %v", err)
	}
	var rawAuditDetail string
	if err := db.SQL().QueryRowContext(ctx, `SELECT detail_json FROM audit_log ORDER BY seq DESC LIMIT 1`).Scan(&rawAuditDetail); err != nil {
		t.Fatalf("select audit_log.detail_json: %v", err)
	}
	assertNoLeak("audit_log.detail_json", rawAuditDetail)
	var parsedAudit map[string]any
	if err := json.Unmarshal([]byte(rawAuditDetail), &parsedAudit); err != nil {
		t.Fatalf("unmarshal audit_log.detail_json: %v", err)
	}
	if parsedAudit["action_ok"] != true {
		t.Errorf("audit_log.detail_json action_ok = %v, want true", parsedAudit["action_ok"])
	}
}
