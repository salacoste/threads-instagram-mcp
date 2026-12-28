package audit_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/graph"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

const testAuditRedirectURI = "https://cb.example/oauth/meta/callback"

// opsAuditHook bridges ops.Service lifecycle transitions to audit.Log using ActOpTransition.
type opsAuditHook struct {
	db  *store.DB
	log *audit.Log
}

func (h *opsAuditHook) RecordOpEvent(ctx context.Context, ev ops.AuditEvent) error {
	// Skip initial Prepare ("" -> PREPARED) when testing transition rows, or record transitions with non-empty FromPhase.
	if ev.FromPhase == "" {
		return nil
	}
	actor := ev.Actor
	if ev.ToPhase == domain.EXPIRED && actor == ops.ActorSystem {
		actor = "system:expirer"
	}
	var version int64
	if op, err := h.db.Operations().Get(ctx, ev.OpID); err == nil {
		version = op.Version
	}
	_, err := h.log.Append(ctx, audit.Entry{
		At:          ev.At,
		PrincipalID: ev.PrincipalID,
		Actor:       actor,
		Action:      audit.ActOpTransition,
		Target:      ev.OpID,
		OpID:        ev.OpID,
		Detail: map[string]any{
			"from":    string(ev.FromPhase),
			"to":      string(ev.ToPhase),
			"version": version,
		},
	})
	return err
}

func recordGateDecision(ctx context.Context, log *audit.Log, in confirm.GateInput, dec confirm.GateDecision) error {
	var (
		decision string
		channel  string
		reason   string
	)
	switch d := dec.(type) {
	case confirm.Proceed:
		decision = "allow"
		channel = d.Approval.Channel()
		reason = "approved"
	case confirm.Deny:
		decision = "deny"
		if in.ToolCodeEnabled {
			channel = string(confirm.ChannelToolCode)
		}
		reason = d.Reason
	default:
		return nil
	}
	_, err := log.Append(ctx, audit.Entry{
		At:          in.Now,
		PrincipalID: in.Op.Principal,
		Actor:       "principal:" + in.Op.Principal,
		Action:      audit.ActGateDecision,
		Target:      in.Op.ID,
		OpID:        in.Op.ID,
		Detail: map[string]any{
			"class":    string(in.Class),
			"channel":  channel,
			"decision": decision,
			"reason":   reason,
		},
	})
	return err
}

func parseDetailMap(t *testing.T, raw string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("unmarshal detail_json %q: %v", raw, err)
	}
	return m
}

func testGateStateKey() []byte {
	return []byte("0123456789abcdef0123456789abcdef")
}

func writeKeyFile(t *testing.T, dir, name string, raw []byte) string {
	t.Helper()
	p := filepath.Join(dir, name)
	encoded := base64.StdEncoding.EncodeToString(raw)
	if err := os.WriteFile(p, []byte(encoded+"\n"), 0o600); err != nil {
		t.Fatalf("write key file %s: %v", name, err)
	}
	return p
}

// T-09-02-1
// FR-070 AC1
func TestAuditSources_GateDecisionRecorded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	log := audit.NewLog(db.DB, audit.WithClock(clk), audit.WithRegistry(obs.NewSecretRegistry()))
	gate := confirm.NewGate(testGateStateKey())

	// Case 1: PREPARED write op allowed via mrtr (round 1 -> round 2 Proceed).
	writeMeta := confirm.OpMeta{
		ID:        "op_write_1",
		Digest:    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Principal: "pr_1",
		Preview:   "Hello Threads",
		ExpiresAt: testkit.T0.Add(15 * time.Minute),
	}
	inWrite := confirm.GateInput{
		Class:     confirm.ClassWrite,
		Caps:      confirm.Caps{MRTRForm: true},
		Era:       confirm.EraModern,
		Transport: confirm.TransportStdio,
		Mode:      confirm.ModeLocal,
		Source:    confirm.SourceInteractive,
		Op:        writeMeta,
		Now:       testkit.T0,
	}
	ni, ok := gate.Decide(inWrite).(confirm.NeedInput)
	if !ok {
		t.Fatalf("expected NeedInput on round 1")
	}
	inWrite.RequestState = ni.RequestState
	inWrite.Responses = &confirm.Responses{Decision: "approve"}
	decAllow := gate.Decide(inWrite)
	if _, ok := decAllow.(confirm.Proceed); !ok {
		t.Fatalf("expected Proceed on round 2, got %T", decAllow)
	}
	if err := recordGateDecision(ctx, log, inWrite, decAllow); err != nil {
		t.Fatalf("recordGateDecision allow: %v", err)
	}

	// Case 2: Destructive op denied on tool_code (human-only confirmation required).
	destrMeta := confirm.OpMeta{
		ID:        "op_destr_1",
		Digest:    "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Principal: "pr_1",
		Preview:   "Delete post 123",
		ExpiresAt: testkit.T0.Add(15 * time.Minute),
	}
	inDestr := confirm.GateInput{
		Class:           confirm.ClassDestructive,
		Caps:            confirm.Caps{},
		Era:             confirm.EraLegacy,
		Transport:       confirm.TransportStdio,
		Mode:            confirm.ModeLocal,
		ToolCodeEnabled: true,
		Source:          confirm.SourceInteractive,
		Op:              destrMeta,
		Now:             testkit.T0,
	}
	decDeny := gate.Decide(inDestr)
	if _, ok := decDeny.(confirm.Deny); !ok {
		t.Fatalf("expected Deny for destructive op on tool_code, got %T", decDeny)
	}
	if err := recordGateDecision(ctx, log, inDestr, decDeny); err != nil {
		t.Fatalf("recordGateDecision deny: %v", err)
	}

	rows := readAllAuditRows(t, db)
	if len(rows) != 2 {
		t.Fatalf("audit_log rows = %d, want 2", len(rows))
	}

	// Verify row 1 (allow-mrtr).
	if rows[0].action != audit.ActGateDecision || rows[0].opID != "op_write_1" {
		t.Errorf("row[0] = (%q, %q), want (%q, op_write_1)", rows[0].action, rows[0].opID, audit.ActGateDecision)
	}
	d0 := parseDetailMap(t, rows[0].detailJSON)
	if d0["class"] != "write" || d0["channel"] != "mrtr" || d0["decision"] != "allow" {
		t.Errorf("row[0] detail = %v, want class=write channel=mrtr decision=allow", d0)
	}

	// Verify row 2 (deny-tool_code-destructive).
	if rows[1].action != audit.ActGateDecision || rows[1].opID != "op_destr_1" {
		t.Errorf("row[1] = (%q, %q), want (%q, op_destr_1)", rows[1].action, rows[1].opID, audit.ActGateDecision)
	}
	d1 := parseDetailMap(t, rows[1].detailJSON)
	if d1["class"] != "destructive" || d1["channel"] != "tool_code" || d1["decision"] != "deny" {
		t.Errorf("row[1] detail = %v, want class=destructive channel=tool_code decision=deny", d1)
	}

	if n, firstBad, err := audit.Verify(ctx, db.DB); err != nil || firstBad != 0 || n != 2 {
		t.Fatalf("Verify() = (%d, %d, %v), want (2, 0, nil)", n, firstBad, err)
	}
}

// T-09-02-2
// FR-070 AC1
func TestAuditSources_OpsTransitionsMirrorEvents(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	log := audit.NewLog(db.DB, audit.WithClock(clk), audit.WithRegistry(obs.NewSecretRegistry()))
	ids := testkit.SeqIDGen()
	codes := confirm.NewCodes(db.DB, clk, []byte("pepper-for-audit-sources-test-01"), nil)
	svc := ops.New(db.DB, clk, ids, nil, ops.WithAuditHook(&opsAuditHook{db: db.DB, log: log}))

	op, err := svc.Prepare(ctx, ops.PrepareInput{
		Principal: "pr_1",
		AccountID: "acc_1",
		Intent:    domain.PostIntent{Text: "Lifecycle test"},
		Preview:   "Lifecycle test",
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	approval := testkit.ApproveViaToolCode(t, codes, op)
	if _, err := svc.Approve(ctx, approval); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if _, err := svc.Cancel(ctx, op.ID, "principal:pr_1", "user_cancelled"); err != nil {
		t.Fatalf("Cancel: %v", err)
	}

	// Read operation_events transitions (excluding initial "" -> PREPARED).
	evRows, err := db.SQL().QueryContext(ctx,
		`SELECT from_phase, to_phase FROM operation_events WHERE op_id = ? AND from_phase != '' ORDER BY id ASC`,
		op.ID,
	)
	if err != nil {
		t.Fatalf("query operation_events: %v", err)
	}
	defer func() { _ = evRows.Close() }()

	type pair struct{ from, to string }
	var events []pair
	for evRows.Next() {
		var p pair
		if err := evRows.Scan(&p.from, &p.to); err != nil {
			t.Fatalf("scan event: %v", err)
		}
		events = append(events, p)
	}
	if len(events) != 2 {
		t.Fatalf("operation_events transition count = %d, want 2", len(events))
	}

	auditRows := readAllAuditRows(t, db)
	if len(auditRows) != 2 {
		t.Fatalf("audit_log rows = %d, want 2", len(auditRows))
	}

	for i, ev := range events {
		ar := auditRows[i]
		if ar.action != audit.ActOpTransition || ar.opID != op.ID || ar.target != op.ID {
			t.Errorf("row[%d] = (action=%q, opID=%q, target=%q), want (%q, %q, %q)",
				i, ar.action, ar.opID, ar.target, audit.ActOpTransition, op.ID, op.ID)
		}
		d := parseDetailMap(t, ar.detailJSON)
		if d["from"] != ev.from || d["to"] != ev.to {
			t.Errorf("row[%d] from/to = (%v, %v), want (%q, %q)", i, d["from"], d["to"], ev.from, ev.to)
		}
	}

	if n, firstBad, err := audit.Verify(ctx, db.DB); err != nil || firstBad != 0 || n != 2 {
		t.Fatalf("Verify() = (%d, %d, %v), want (2, 0, nil)", n, firstBad, err)
	}
}

// T-09-02-3
// FR-070 AC1
func TestAuditSources_TransitionAndAuditAtomic(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	log := audit.NewLog(db.DB, audit.WithClock(clk), audit.WithRegistry(obs.NewSecretRegistry()))
	ids := testkit.SeqIDGen()
	codes := confirm.NewCodes(db.DB, clk, []byte("pepper-for-audit-atomic-test-001"), nil)
	svc := ops.New(db.DB, clk, ids, nil, ops.WithAuditHook(&opsAuditHook{db: db.DB, log: log}))

	op, err := svc.Prepare(ctx, ops.PrepareInput{
		Principal: "pr_1",
		AccountID: "acc_1",
		Intent:    domain.PostIntent{Text: "Atomic test"},
		Preview:   "Atomic test",
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	approval := testkit.ApproveViaToolCode(t, codes, op)

	// Inject commit failure on Approve.
	db.FailNextCommit()
	if _, err := svc.Approve(ctx, approval); err == nil {
		t.Fatalf("Approve() succeeded despite FailNextCommit()")
	}

	// Verify neither operation_events (PREPARED->APPROVED) nor op.transition audit row exists.
	var evCount int
	if err := db.SQL().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM operation_events WHERE op_id = ? AND to_phase = ?`,
		op.ID, string(domain.APPROVED),
	).Scan(&evCount); err != nil {
		t.Fatalf("count events: %v", err)
	}
	if evCount != 0 {
		t.Fatalf("operation_events APPROVED count = %d, want 0", evCount)
	}

	auditRows := readAllAuditRows(t, db)
	if len(auditRows) != 0 {
		t.Fatalf("audit_log rows = %d, want 0", len(auditRows))
	}

	if n, firstBad, err := audit.Verify(ctx, db.DB); err != nil || firstBad != 0 || n != 0 {
		t.Fatalf("Verify() = (%d, %d, %v), want (0, 0, nil)", n, firstBad, err)
	}
}

// T-09-02-4
// FR-070 AC1
func TestAuditSources_ExpirerActorSystem(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	log := audit.NewLog(db.DB, audit.WithClock(clk), audit.WithRegistry(obs.NewSecretRegistry()))
	ids := testkit.SeqIDGen()
	svc := ops.New(db.DB, clk, ids, nil, ops.WithAuditHook(&opsAuditHook{db: db.DB, log: log}))

	op, err := svc.Prepare(ctx, ops.PrepareInput{
		Principal: "pr_1",
		AccountID: "acc_1",
		Intent:    domain.PostIntent{Text: "Expiring op"},
		Preview:   "Expiring op",
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	// Advance clock past PreparedTTL (15m + 1s).
	clk.Advance(ops.PreparedTTL + time.Second)

	expired, err := svc.ExpireDue(ctx)
	if err != nil {
		t.Fatalf("ExpireDue: %v", err)
	}
	if expired != 1 {
		t.Fatalf("ExpireDue = %d, want 1", expired)
	}

	rows := readAllAuditRows(t, db)
	if len(rows) != 1 {
		t.Fatalf("audit_log rows = %d, want 1", len(rows))
	}
	if rows[0].action != audit.ActOpTransition || rows[0].actor != "system:expirer" || rows[0].opID != op.ID {
		t.Errorf("row[0] = (action=%q, actor=%q, opID=%q), want (%q, system:expirer, %q)",
			rows[0].action, rows[0].actor, rows[0].opID, audit.ActOpTransition, op.ID)
	}
	d := parseDetailMap(t, rows[0].detailJSON)
	if d["from"] != string(domain.PREPARED) || d["to"] != string(domain.EXPIRED) {
		t.Errorf("detail = %v, want from=PREPARED to=EXPIRED", d)
	}

	if n, firstBad, err := audit.Verify(ctx, db.DB); err != nil || firstBad != 0 || n != 1 {
		t.Fatalf("Verify() = (%d, %d, %v), want (1, 0, nil)", n, firstBad, err)
	}
}

// T-09-02-5
// FR-070 AC1
func TestAuditSources_ConnectDisconnectAudited(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)

	synctest.Test(t, func(t *testing.T) {
		clk := clock.Real{}
		mf := metafake.New(t)
		mf.Seed("one-account")
		mf.SeedApp(metafake.App{
			ClientID:     "app_1",
			ClientSecret: "secret_1",
			RedirectURIs: []string{testAuditRedirectURI},
		})

		reg := obs.NewSecretRegistry()
		kek := secrets.StaticKEK("kek-connect-1", bytes.Repeat([]byte{0x11}, secrets.KEKSize))
		env := secrets.NewEnvelope(kek)
		tokStore := accounts.NewTokenStore(db.DB, env, clk, reg)
		acctReg := accounts.NewRegistry(db.DB, tokStore, clk, testkit.SeqIDGen())
		gClient := &graph.Client{
			Doer:  &http.Client{Transport: mf.RoundTripper()},
			Clock: clk,
		}
		api := threads.New(gClient)
		conn := accounts.NewConnector(db.DB, acctReg, tokStore, api, clk, accounts.OAuthConfig{
			ClientID:     "app_1",
			ClientSecret: "secret_1",
			RedirectURI:  testAuditRedirectURI,
		})
		auditLog := audit.NewLog(db.DB, audit.WithClock(clk), audit.WithRegistry(reg))

		// 1. OAuth connect.
		start, err := conn.StartConnect(ctx, "pr_1", []string{"threads.read"})
		if err != nil {
			t.Fatalf("StartConnect: %v", err)
		}
		redir, err := mf.OAuth().Approve(start.AuthorizeURL, metafake.Grant{})
		if err != nil {
			t.Fatalf("mf.OAuth().Approve: %v", err)
		}
		u, err := url.Parse(redir)
		if err != nil {
			t.Fatalf("parse redirect: %v", err)
		}
		res, err := conn.Callback(ctx, "pr_1", u.Query().Get("state"), u.Query().Get("code"))
		if err != nil {
			t.Fatalf("Callback: %v", err)
		}
		if _, err := auditLog.Append(ctx, audit.Entry{
			PrincipalID: "pr_1",
			Actor:       "principal:pr_1",
			Action:      audit.ActAccountConnect,
			Target:      res.Account.ID,
			Detail: map[string]any{
				"platform": res.Account.Platform,
				"handle":   res.Account.Handle,
				"source":   accounts.TokenSourceOAuth,
				"scopes":   res.Account.Scopes,
			},
		}); err != nil {
			t.Fatalf("audit account.connect: %v", err)
		}

		// Grab stored token so we can assert it never appears in audit_log.
		storedTok, err := tokStore.Get(ctx, "pr_1", res.Account.ID, accounts.TokenKindLongLived)
		if err != nil {
			t.Fatalf("tokStore.Get: %v", err)
		}

		// 2. Disconnect.
		disc, err := acctReg.Disconnect(ctx, "pr_1", res.Account.ID)
		if err != nil {
			t.Fatalf("Disconnect: %v", err)
		}
		if _, err := auditLog.Append(ctx, audit.Entry{
			PrincipalID: "pr_1",
			Actor:       "principal:pr_1",
			Action:      audit.ActAccountDisconnect,
			Target:      disc.ID,
			Detail: map[string]any{
				"platform": disc.Platform,
				"handle":   disc.Handle,
				"purged":   true,
			},
		}); err != nil {
			t.Fatalf("audit account.disconnect: %v", err)
		}

		rows := readAllAuditRows(t, db)
		if len(rows) != 2 {
			t.Fatalf("audit_log rows = %d, want 2", len(rows))
		}
		if rows[0].action != audit.ActAccountConnect || rows[0].target != res.Account.ID {
			t.Errorf("row[0] = (%q, %q), want (%q, %q)", rows[0].action, rows[0].target, audit.ActAccountConnect, res.Account.ID)
		}
		d0 := parseDetailMap(t, rows[0].detailJSON)
		if d0["source"] != accounts.TokenSourceOAuth || d0["handle"] != metafake.OneAccountHandle {
			t.Errorf("row[0] detail = %v", d0)
		}

		if rows[1].action != audit.ActAccountDisconnect || rows[1].target != disc.ID {
			t.Errorf("row[1] = (%q, %q), want (%q, %q)", rows[1].action, rows[1].target, audit.ActAccountDisconnect, disc.ID)
		}
		d1 := parseDetailMap(t, rows[1].detailJSON)
		if d1["purged"] != true {
			t.Errorf("row[1] detail purged = %v, want true", d1["purged"])
		}

		for i, r := range rows {
			if storedTok.Value != "" && strings.Contains(r.detailJSON, storedTok.Value) {
				t.Errorf("row[%d] leaked raw token in detail_json", i)
			}
		}

		if n, firstBad, err := audit.Verify(ctx, db.DB); err != nil || firstBad != 0 || n != 2 {
			t.Fatalf("Verify() = (%d, %d, %v), want (2, 0, nil)", n, firstBad, err)
		}
	})
}

// T-09-02-6
// FR-070 AC1
func TestAuditSources_KeysRotateAuditedWithoutKeyMaterial(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	reg := obs.NewSecretRegistry()
	auditLog := audit.NewLog(db.DB, audit.WithClock(clk), audit.WithRegistry(reg))

	dir := t.TempDir()
	rawK1 := bytes.Repeat([]byte{0x41}, secrets.KEKSize)
	rawK2 := bytes.Repeat([]byte{0x42}, secrets.KEKSize)
	b64K1 := base64.StdEncoding.EncodeToString(rawK1)
	b64K2 := base64.StdEncoding.EncodeToString(rawK2)
	k1Path := writeKeyFile(t, dir, "k1.key", rawK1)
	k2Path := writeKeyFile(t, dir, "k2.key", rawK2)

	oldKEK := secrets.FileKEK(k1Path)
	newKEK := secrets.FileKEK(k2Path)
	tokStore := accounts.NewTokenStore(db.DB, secrets.NewEnvelope(oldKEK), clk, reg)
	acctReg := accounts.NewRegistry(db.DB, tokStore, clk, testkit.SeqIDGen())

	for _, handle := range []string{"alice", "bob"} {
		acct, err := acctReg.UpsertAccount(ctx, accounts.UpsertAccountParams{
			PrincipalID: "pr_1",
			Platform:    accounts.PlatformThreads,
			MetaUserID:  "u_" + handle,
			Handle:      handle,
		})
		if err != nil {
			t.Fatalf("UpsertAccount %s: %v", handle, err)
		}
		if err := tokStore.Put(ctx, accounts.Token{
			AccountID: acct.ID,
			Kind:      accounts.TokenKindLongLived,
			Value:     "tok_" + handle + "_secret",
			ExpiresAt: testkit.T0.Add(60 * 24 * time.Hour),
			Source:    accounts.TokenSourceImported,
		}); err != nil {
			t.Fatalf("TokenStore.Put %s: %v", handle, err)
		}
	}

	report, err := accounts.Rotate(ctx, db.DB, oldKEK, newKEK)
	if err != nil {
		t.Fatalf("accounts.Rotate: %v", err)
	}
	if _, err := auditLog.Append(ctx, audit.Entry{
		PrincipalID: "local",
		Actor:       "cli",
		Action:      audit.ActKeysRotate,
		Target:      "kek",
		Detail: map[string]any{
			"old_kek_id": report.OldKEKID,
			"new_kek_id": report.NewKEKID,
			"rewrapped":  report.Rows,
		},
	}); err != nil {
		t.Fatalf("audit keys.rotate: %v", err)
	}

	rows := readAllAuditRows(t, db)
	if len(rows) != 1 {
		t.Fatalf("audit_log rows = %d, want 1", len(rows))
	}
	if rows[0].action != audit.ActKeysRotate || rows[0].target != "kek" {
		t.Errorf("row[0] = (%q, %q), want (%q, kek)", rows[0].action, rows[0].target, audit.ActKeysRotate)
	}
	d := parseDetailMap(t, rows[0].detailJSON)
	if d["old_kek_id"] != secrets.KEKID(rawK1) || d["new_kek_id"] != secrets.KEKID(rawK2) {
		t.Errorf("kek ids = (%v, %v), want (%q, %q)", d["old_kek_id"], d["new_kek_id"], secrets.KEKID(rawK1), secrets.KEKID(rawK2))
	}
	if rew, ok := d["rewrapped"].(float64); !ok || int(rew) != 2 {
		t.Errorf("rewrapped = %v, want 2", d["rewrapped"])
	}
	for _, forbidden := range []string{string(rawK1), string(rawK2), b64K1, b64K2} {
		if strings.Contains(rows[0].detailJSON, forbidden) {
			t.Errorf("audit detail_json leaked key material")
		}
	}

	if n, firstBad, err := audit.Verify(ctx, db.DB); err != nil || firstBad != 0 || n != 1 {
		t.Fatalf("Verify() = (%d, %d, %v), want (1, 0, nil)", n, firstBad, err)
	}
}

// T-09-02-7
// FR-070 AC1
// FR-070 AC2
func TestAuditSources_SweepNoMarkerSecrets(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	markers := testkit.MarkerSecrets()

	reg := obs.NewSecretRegistry()
	for _, m := range markers.All() {
		reg.Register(m)
	}
	auditLog := audit.NewLog(db.DB, audit.WithClock(clk), audit.WithRegistry(reg))
	ids := testkit.SeqIDGen()
	codes := confirm.NewCodes(db.DB, clk, []byte(markers.Pepper), reg)
	svc := ops.New(db.DB, clk, ids, nil, ops.WithAuditHook(&opsAuditHook{db: db.DB, log: auditLog}))

	// 1. Gate decision carrying a marker secret in reason/detail (must be redacted).
	if _, err := auditLog.Append(ctx, audit.Entry{
		PrincipalID: "pr_1",
		Actor:       "principal:pr_1",
		Action:      audit.ActGateDecision,
		Target:      "op_sweep_1",
		OpID:        "op_sweep_1",
		Detail: map[string]any{
			"class":    "write",
			"channel":  "mrtr",
			"decision": "allow",
			"reason":   "approved with code " + markers.ApprovalCode,
		},
	}); err != nil {
		t.Fatalf("append gate.decision: %v", err)
	}

	// 2. Ops Prepare -> Approve -> Cancel (2 op.transition rows).
	op1, err := svc.Prepare(ctx, ops.PrepareInput{
		Principal: "pr_1",
		AccountID: "acc_1",
		Intent:    domain.PostIntent{Text: "Post referencing " + markers.MetaToken},
		Preview:   "Preview",
	})
	if err != nil {
		t.Fatalf("Prepare op1: %v", err)
	}
	approval := testkit.ApproveViaToolCode(t, codes, op1)
	if _, err := svc.Approve(ctx, approval); err != nil {
		t.Fatalf("Approve op1: %v", err)
	}
	if _, err := svc.Cancel(ctx, op1.ID, "principal:pr_1", "cancel "+markers.MCPToken); err != nil {
		t.Fatalf("Cancel op1: %v", err)
	}

	// 3. Ops ExpireDue (1 op.transition row with system:expirer).
	if _, err := svc.Prepare(ctx, ops.PrepareInput{
		Principal: "pr_1",
		AccountID: "acc_1",
		Intent:    domain.PostIntent{Text: "Expiring"},
		Preview:   "Expiring",
	}); err != nil {
		t.Fatalf("Prepare op2: %v", err)
	}
	clk.Advance(ops.PreparedTTL + time.Second)
	if _, err := svc.ExpireDue(ctx); err != nil {
		t.Fatalf("ExpireDue: %v", err)
	}

	// 4. Account connect + disconnect + keys rotate with marker tokens stored in TokenStore.
	oldKEK := secrets.StaticKEK("kek-old", bytes.Repeat([]byte{0x51}, secrets.KEKSize))
	newKEK := secrets.StaticKEK("kek-new", bytes.Repeat([]byte{0x52}, secrets.KEKSize))
	tokStore := accounts.NewTokenStore(db.DB, secrets.NewEnvelope(oldKEK), clk, reg)
	acctReg := accounts.NewRegistry(db.DB, tokStore, clk, ids)

	acct, err := acctReg.UpsertAccount(ctx, accounts.UpsertAccountParams{
		PrincipalID: "pr_1",
		Platform:    accounts.PlatformThreads,
		MetaUserID:  "u_sweep",
		Handle:      "alice",
	})
	if err != nil {
		t.Fatalf("UpsertAccount: %v", err)
	}
	if err := tokStore.Put(ctx, accounts.Token{
		AccountID: acct.ID,
		Kind:      accounts.TokenKindLongLived,
		Value:     markers.MetaToken,
		ExpiresAt: clk.Now().Add(60 * 24 * time.Hour),
		Source:    accounts.TokenSourceImported,
	}); err != nil {
		t.Fatalf("TokenStore.Put: %v", err)
	}
	if _, err := auditLog.Append(ctx, audit.Entry{
		PrincipalID: "pr_1",
		Actor:       "cli",
		Action:      audit.ActAccountConnect,
		Target:      acct.ID,
		Detail: map[string]any{
			"platform":   acct.Platform,
			"handle":     acct.Handle,
			"source":     accounts.TokenSourceImported,
			"raw_token":  markers.MetaToken,
			"app_secret": markers.AppSecret,
		},
	}); err != nil {
		t.Fatalf("audit account.connect: %v", err)
	}

	report, err := accounts.Rotate(ctx, db.DB, oldKEK, newKEK)
	if err != nil {
		t.Fatalf("accounts.Rotate: %v", err)
	}
	if _, err := auditLog.Append(ctx, audit.Entry{
		PrincipalID: "local",
		Actor:       "cli",
		Action:      audit.ActKeysRotate,
		Target:      "kek",
		Detail: map[string]any{
			"old_kek_id": report.OldKEKID,
			"new_kek_id": report.NewKEKID,
			"rewrapped":  report.Rows,
			"hmac_key":   markers.HMACKey,
		},
	}); err != nil {
		t.Fatalf("audit keys.rotate: %v", err)
	}

	if _, err := acctReg.Disconnect(ctx, "pr_1", acct.ID); err != nil {
		t.Fatalf("Disconnect: %v", err)
	}
	if _, err := auditLog.Append(ctx, audit.Entry{
		PrincipalID: "pr_1",
		Actor:       "principal:pr_1",
		Action:      audit.ActAccountDisconnect,
		Target:      acct.ID,
		Detail: map[string]any{
			"platform": acct.Platform,
			"handle":   acct.Handle,
			"purged":   true,
			"token_b":  markers.MetaTokenB,
		},
	}); err != nil {
		t.Fatalf("audit account.disconnect: %v", err)
	}

	// Scan EVERY column of EVERY audit_log row for any marker secret.
	rows := readAllAuditRows(t, db)
	const wantRows = 7 // 1 gate + 2 op transitions + 1 expire + 1 connect + 1 rotate + 1 disconnect
	if len(rows) != wantRows {
		t.Fatalf("audit_log rows = %d, want %d", len(rows), wantRows)
	}
	var dump bytes.Buffer
	for _, r := range rows {
		dump.WriteString(r.at)
		dump.WriteString(r.principalID)
		dump.WriteString(r.actor)
		dump.WriteString(r.action)
		dump.WriteString(r.target)
		dump.WriteString(r.opID)
		dump.WriteString(r.detailJSON)
		dump.WriteString(r.prevHash)
		dump.WriteString(r.hash)
	}
	testkit.ScanForMarkers(t, "audit_log sweep", dump.Bytes())

	// Verify hash chain integrity across all rows.
	n, firstBad, err := audit.Verify(ctx, db.DB)
	if err != nil || firstBad != 0 || n != wantRows {
		t.Fatalf("audit.Verify() = (%d, %d, %v), want (%d, 0, nil)", n, firstBad, err, wantRows)
	}
}
