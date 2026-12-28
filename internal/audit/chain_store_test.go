package audit_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

type rawAuditRow struct {
	seq         int64
	at          string
	principalID string
	actor       string
	action      string
	target      string
	opID        string
	detailJSON  string
	prevHash    string
	hash        string
}

func readAllAuditRows(t *testing.T, db *testkit.DB) []rawAuditRow {
	t.Helper()
	rows, err := db.SQL().QueryContext(context.Background(), `
		SELECT seq, at, principal_id, actor, action, target, op_id, detail_json, prev_hash, hash
		FROM audit_log
		ORDER BY seq ASC`)
	if err != nil {
		t.Fatalf("query audit_log: %v", err)
	}
	defer func() { _ = rows.Close() }()

	var out []rawAuditRow
	for rows.Next() {
		var r rawAuditRow
		if err := rows.Scan(&r.seq, &r.at, &r.principalID, &r.actor, &r.action, &r.target, &r.opID, &r.detailJSON, &r.prevHash, &r.hash); err != nil {
			t.Fatalf("scan audit_log: %v", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate audit_log: %v", err)
	}
	return out
}

func testRecomputeHash(prevHash string, canonical []byte) string {
	h := sha256.New()
	_, _ = h.Write([]byte(prevHash))
	_, _ = h.Write(canonical)
	return hex.EncodeToString(h.Sum(nil))
}

// T-09-01-2
// FR-070 AC2
func TestAuditLog_HashChainI6(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t)
	log := audit.NewLog(db.DB, audit.WithClock(clk), audit.WithRegistry(obs.NewSecretRegistry()))

	entries := []audit.Entry{
		{
			PrincipalID: "pr_1",
			Actor:       "principal:pr_1",
			Action:      audit.ActAccountConnect,
			Target:      "acc_1",
			Detail:      map[string]any{"platform": "threads", "handle": "@alice", "source": "oauth"},
		},
		{
			PrincipalID: "pr_1",
			Actor:       "principal:pr_1",
			Action:      audit.ActGateDecision,
			Target:      "op_1",
			OpID:        "op_1",
			Detail:      map[string]any{"class": "write", "channel": "mrtr", "decision": "allow", "reason": "ok"},
		},
		{
			PrincipalID: "pr_1",
			Actor:       "principal:pr_1",
			Action:      audit.ActOpTransition,
			Target:      "op_1",
			OpID:        "op_1",
			Detail:      map[string]any{"from": "PREPARED", "to": "APPROVED", "version": 2},
		},
	}

	times := make([]time.Time, len(entries))
	for i, e := range entries {
		if i > 0 {
			clk.Advance(time.Second)
		}
		times[i] = clk.Now().UTC()
		seq, err := log.Append(ctx, e)
		if err != nil {
			t.Fatalf("Append(%d) = %v", i, err)
		}
		if seq != int64(i+1) {
			t.Fatalf("Append(%d) seq = %d, want %d", i, seq, i+1)
		}
	}

	rows := readAllAuditRows(t, db)
	if len(rows) != 3 {
		t.Fatalf("got %d rows, want 3", len(rows))
	}

	wantPrev := audit.GenesisPrevHash
	for i, r := range rows {
		wantSeq := int64(i + 1)
		if r.seq != wantSeq {
			t.Errorf("row %d seq = %d, want %d", i, r.seq, wantSeq)
		}
		if r.prevHash != wantPrev {
			t.Errorf("row %d prev_hash = %q, want %q", i, r.prevHash, wantPrev)
		}
		e := entries[i]
		e.At = times[i]
		canonical, err := audit.Canonical(wantSeq, e)
		if err != nil {
			t.Fatalf("Canonical(%d) = %v", wantSeq, err)
		}
		wantHash := testRecomputeHash(wantPrev, canonical)
		if r.hash != wantHash {
			t.Errorf("row %d hash = %q, want %q", i, r.hash, wantHash)
		}
		wantPrev = r.hash
	}

	n, firstBad, err := audit.Verify(ctx, db.DB)
	if err != nil {
		t.Fatalf("Verify() error = %v", err)
	}
	if n != 3 || firstBad != 0 {
		t.Fatalf("Verify() = (n=%d, firstBad=%d), want (3, 0)", n, firstBad)
	}
}

// T-09-01-3
// FR-070 AC2
func TestAuditLog_AppendOnlyTriggers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testkit.NewDB(t)
	log := audit.NewLog(db.DB, audit.WithClock(testkit.FixedClock(testkit.T0)), audit.WithRegistry(obs.NewSecretRegistry()))

	for i := 0; i < 2; i++ {
		if _, err := log.Append(ctx, audit.Entry{
			PrincipalID: "pr_1",
			Actor:       "principal:pr_1",
			Action:      audit.ActOpTransition,
			Target:      fmt.Sprintf("op_%d", i+1),
		}); err != nil {
			t.Fatalf("Append(%d) = %v", i, err)
		}
	}
	before := readAllAuditRows(t, db)

	cases := []struct {
		name  string
		query string
	}{
		{name: "UPDATE", query: `UPDATE audit_log SET action = 'tampered' WHERE seq = 1`},
		{name: "DELETE", query: `DELETE FROM audit_log WHERE seq = 1`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := db.SQL().ExecContext(ctx, tc.query)
			if err == nil {
				t.Fatalf("%s succeeded on audit_log, want append-only trigger error", tc.name)
			}
			if !strings.Contains(strings.ToLower(err.Error()), "append-only") {
				t.Fatalf("%s error = %q, want message containing \"append-only\"", tc.name, err.Error())
			}
			after := readAllAuditRows(t, db)
			if len(after) != len(before) || after[0] != before[0] || after[1] != before[1] {
				t.Fatalf("rows changed after rejected %s: before=%+v after=%+v", tc.name, before, after)
			}
		})
	}
}

// T-09-01-4
// FR-070 AC2
func TestAuditLog_RedactsMarkerSecretsI5(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testkit.NewDB(t)

	markers := testkit.MarkerSecrets()
	reg := obs.NewSecretRegistry()
	for _, m := range markers.All() {
		reg.Register(m)
	}
	log := audit.NewLog(db.DB, audit.WithClock(testkit.FixedClock(testkit.T0)), audit.WithRegistry(reg))

	for i, m := range markers.All() {
		_, err := log.Append(ctx, audit.Entry{
			PrincipalID: "pr_1",
			Actor:       "principal:pr_1",
			Action:      audit.ActAccountConnect,
			Target:      fmt.Sprintf("acc_%d", i+1),
			Detail: map[string]any{
				"token":        m,
				"access_token": m,
				"note":         "leaked=" + m,
			},
		})
		if err != nil {
			t.Fatalf("Append(marker %d) = %v", i, err)
		}
	}

	rows := readAllAuditRows(t, db)
	if len(rows) != len(markers.All()) {
		t.Fatalf("got %d rows, want %d", len(rows), len(markers.All()))
	}
	for _, r := range rows {
		joined := strings.Join([]string{
			r.at, r.principalID, r.actor, r.action, r.target, r.opID, r.detailJSON, r.prevHash, r.hash,
		}, "\n")
		testkit.ScanForMarkers(t, fmt.Sprintf("audit_log seq=%d", r.seq), []byte(joined))
		if !strings.Contains(r.detailJSON, obs.RedactedValue) {
			t.Errorf("seq=%d detail_json = %s, want %q", r.seq, r.detailJSON, obs.RedactedValue)
		}
	}

	n, firstBad, err := audit.Verify(ctx, db.DB)
	if err != nil {
		t.Fatalf("Verify() = %v", err)
	}
	if n != len(markers.All()) || firstBad != 0 {
		t.Fatalf("Verify() = (%d, %d), want (%d, 0)", n, firstBad, len(markers.All()))
	}
}

// T-09-01-5
// FR-070 AC2
func TestAuditLog_ConcurrentAppendGaplessSeq(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testkit.NewDB(t)
	log := audit.NewLog(db.DB, audit.WithClock(testkit.FixedClock(testkit.T0)), audit.WithRegistry(obs.NewSecretRegistry()))

	const (
		goroutines = 8
		perWorker  = 10
		total      = goroutines * perWorker
	)

	start := make(chan struct{})
	errCh := make(chan error, total)
	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			<-start
			for j := 0; j < perWorker; j++ {
				if _, err := log.Append(ctx, audit.Entry{
					PrincipalID: "pr_1",
					Actor:       fmt.Sprintf("principal:w%d", worker),
					Action:      audit.ActOpTransition,
					Target:      fmt.Sprintf("op_%d_%d", worker, j),
					Detail:      map[string]any{"worker": worker, "iter": j},
				}); err != nil {
					errCh <- fmt.Errorf("worker %d iter %d: %w", worker, j, err)
					return
				}
			}
		}(g)
	}
	close(start)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatal(err)
	}

	rows := readAllAuditRows(t, db)
	if len(rows) != total {
		t.Fatalf("got %d rows, want %d", len(rows), total)
	}
	for i, r := range rows {
		wantSeq := int64(i + 1)
		if r.seq != wantSeq {
			t.Fatalf("row index %d has seq %d, want %d", i, r.seq, wantSeq)
		}
	}

	n, firstBad, err := audit.Verify(ctx, db.DB)
	if err != nil {
		t.Fatalf("Verify() = %v", err)
	}
	if n != total || firstBad != 0 {
		t.Fatalf("Verify() = (%d, %d), want (%d, 0)", n, firstBad, total)
	}
}

func seedFiveRows(t *testing.T) (*testkit.DB, []rawAuditRow) {
	t.Helper()
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t)
	log := audit.NewLog(db.DB, audit.WithClock(clk), audit.WithRegistry(obs.NewSecretRegistry()))

	for i := 1; i <= 5; i++ {
		clk.Advance(time.Minute)
		if _, err := log.Append(ctx, audit.Entry{
			PrincipalID: "pr_1",
			Actor:       "principal:pr_1",
			Action:      audit.ActOpTransition,
			Target:      fmt.Sprintf("op_%d", i),
			OpID:        fmt.Sprintf("op_%d", i),
			Detail:      map[string]any{"step": i},
		}); err != nil {
			t.Fatalf("seed row %d: %v", i, err)
		}
	}
	return db, readAllAuditRows(t, db)
}

// T-09-01-6
// FR-070 AC2
func TestAuditLog_VerifyDetectsTamper(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("intact", func(t *testing.T) {
		db, _ := seedFiveRows(t)
		n, firstBad, err := audit.Verify(ctx, db.DB)
		if err != nil {
			t.Fatalf("Verify() = %v", err)
		}
		if n != 5 || firstBad != 0 {
			t.Fatalf("Verify() = (n=%d, firstBad=%d), want (5, 0)", n, firstBad)
		}
	})

	t.Run("edit-seq-3", func(t *testing.T) {
		db, _ := seedFiveRows(t)
		testkit.DropAuditTriggers(t, db.DB)
		if _, err := db.SQL().ExecContext(ctx, `UPDATE audit_log SET detail_json = '{"step":999}' WHERE seq = 3`); err != nil {
			t.Fatalf("tamper edit: %v", err)
		}
		_, firstBad, err := audit.Verify(ctx, db.DB)
		if err != nil {
			t.Fatalf("Verify() = %v", err)
		}
		if firstBad != 3 {
			t.Fatalf("Verify() firstBad = %d, want 3", firstBad)
		}
	})

	t.Run("delete-seq-2", func(t *testing.T) {
		db, _ := seedFiveRows(t)
		testkit.DropAuditTriggers(t, db.DB)
		if _, err := db.SQL().ExecContext(ctx, `DELETE FROM audit_log WHERE seq = 2`); err != nil {
			t.Fatalf("tamper delete: %v", err)
		}
		_, firstBad, err := audit.Verify(ctx, db.DB)
		if err != nil {
			t.Fatalf("Verify() = %v", err)
		}
		if firstBad != 2 {
			t.Fatalf("Verify() firstBad = %d, want 2", firstBad)
		}
	})

	t.Run("insert-forged-seq-4", func(t *testing.T) {
		db, rows := seedFiveRows(t)
		testkit.DropAuditTriggers(t, db.DB)
		// Renumber original rows 5->6 and 4->5, then insert a forged row at seq 4.
		if _, err := db.SQL().ExecContext(ctx, `UPDATE audit_log SET seq = 6 WHERE seq = 5`); err != nil {
			t.Fatalf("renumber 5->6: %v", err)
		}
		if _, err := db.SQL().ExecContext(ctx, `UPDATE audit_log SET seq = 5 WHERE seq = 4`); err != nil {
			t.Fatalf("renumber 4->5: %v", err)
		}
		if _, err := db.SQL().ExecContext(ctx, `
			INSERT INTO audit_log (seq, at, principal_id, actor, action, target, op_id, detail_json, prev_hash, hash)
			VALUES (4, ?, 'pr_1', 'principal:attacker', 'op.transition', 'op_forged', 'op_forged', '{"forged":true}', ?, ?)`,
			rows[3].at, rows[2].hash, strings.Repeat("f", 64),
		); err != nil {
			t.Fatalf("insert forged seq 4: %v", err)
		}
		_, firstBad, err := audit.Verify(ctx, db.DB)
		if err != nil {
			t.Fatalf("Verify() = %v", err)
		}
		if firstBad != 4 {
			t.Fatalf("Verify() firstBad = %d, want 4", firstBad)
		}
	})

	t.Run("reorder-swap-at-4-and-5", func(t *testing.T) {
		db, rows := seedFiveRows(t)
		testkit.DropAuditTriggers(t, db.DB)
		if _, err := db.SQL().ExecContext(ctx, `UPDATE audit_log SET at = ? WHERE seq = 4`, rows[4].at); err != nil {
			t.Fatalf("swap at 4: %v", err)
		}
		if _, err := db.SQL().ExecContext(ctx, `UPDATE audit_log SET at = ? WHERE seq = 5`, rows[3].at); err != nil {
			t.Fatalf("swap at 5: %v", err)
		}
		_, firstBad, err := audit.Verify(ctx, db.DB)
		if err != nil {
			t.Fatalf("Verify() = %v", err)
		}
		if firstBad != 4 {
			t.Fatalf("Verify() firstBad = %d, want 4", firstBad)
		}
	})
}

// T-09-01-7
// FR-070 AC2
func TestAuditLog_AppendRollsBackWithTx(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("FailNextCommit", func(t *testing.T) {
		db := testkit.NewDB(t)
		log := audit.NewLog(db.DB, audit.WithClock(testkit.FixedClock(testkit.T0)), audit.WithRegistry(obs.NewSecretRegistry()))

		db.FailNextCommit()
		if _, err := log.Append(ctx, audit.Entry{
			PrincipalID: "pr_1",
			Actor:       "principal:pr_1",
			Action:      audit.ActOpTransition,
			Target:      "op_1",
		}); err == nil {
			t.Fatal("Append() = nil with FailNextCommit set, want error")
		}

		if rows := readAllAuditRows(t, db); len(rows) != 0 {
			t.Fatalf("audit_log has %d rows after failed commit, want 0", len(rows))
		}

		seq, err := log.Append(ctx, audit.Entry{
			PrincipalID: "pr_1",
			Actor:       "principal:pr_1",
			Action:      audit.ActOpTransition,
			Target:      "op_2",
		})
		if err != nil {
			t.Fatalf("subsequent Append() = %v", err)
		}
		if seq != 1 {
			t.Fatalf("subsequent Append() seq = %d, want 1", seq)
		}

		n, firstBad, err := audit.Verify(ctx, db.DB)
		if err != nil {
			t.Fatalf("Verify() = %v", err)
		}
		if n != 1 || firstBad != 0 {
			t.Fatalf("Verify() = (%d, %d), want (1, 0)", n, firstBad)
		}
	})

	t.Run("AppendTx-Rollback", func(t *testing.T) {
		db := testkit.NewDB(t)
		log := audit.NewLog(db.DB, audit.WithClock(testkit.FixedClock(testkit.T0)), audit.WithRegistry(obs.NewSecretRegistry()))

		tx, err := db.SQL().BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("BeginTx() = %v", err)
		}
		seq, err := log.AppendTx(ctx, tx, audit.Entry{
			PrincipalID: "pr_1",
			Actor:       "principal:pr_1",
			Action:      audit.ActGateDecision,
			Target:      "op_1",
		})
		if err != nil {
			_ = tx.Rollback()
			t.Fatalf("AppendTx() = %v", err)
		}
		if seq != 1 {
			_ = tx.Rollback()
			t.Fatalf("AppendTx() seq = %d, want 1", seq)
		}
		if err := tx.Rollback(); err != nil {
			t.Fatalf("Rollback() = %v", err)
		}

		if rows := readAllAuditRows(t, db); len(rows) != 0 {
			t.Fatalf("audit_log has %d rows after tx rollback, want 0", len(rows))
		}

		nextSeq, err := log.Append(ctx, audit.Entry{
			PrincipalID: "pr_1",
			Actor:       "principal:pr_1",
			Action:      audit.ActGateDecision,
			Target:      "op_2",
		})
		if err != nil {
			t.Fatalf("Append() after rollback = %v", err)
		}
		if nextSeq != 1 {
			t.Fatalf("Append() after rollback seq = %d, want 1", nextSeq)
		}
	})
}
