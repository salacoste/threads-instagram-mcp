package crm_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/crm"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func TestContacts_EncryptionMaskingCSVAndAtomicGDPRErasure(t *testing.T) {
	ctx := context.Background()
	tdb := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	env := newTestEnvelope()
	vault := secrets.NewVault(tdb.DB, env, clk)
	auditLog := audit.NewLog(tdb.DB, audit.WithClock(clk))
	st := crm.NewStore(
		tdb.DB,
		crm.WithClock(clk),
		crm.WithEnvelope(env),
		crm.WithVault(vault),
		crm.WithAudit(auditLog),
	)

	secretEmail := "sensitive.lead@example.com"
	contact, err := st.UpsertContact(ctx, crm.ContactUpsert{
		PrincipalID:   "p1",
		AccountID:     "acct_1",
		IGSID:         "igsid_gdpr",
		Username:      "=CMD()|'/C calc'!A0",
		Email:         secretEmail,
		CustomFields:  map[string]string{"plan": "pro-secret-tier"},
		ConsentAt:     clk.Now(),
		ConsentSource: "dm_flow",
		ConsentFlowID: "flw_1",
	})
	if err != nil {
		t.Fatalf("UpsertContact: %v", err)
	}
	if err := st.AddContactTag(ctx, "p1", contact.ID, "+formula-tag"); err != nil {
		t.Fatalf("AddContactTag: %v", err)
	}

	// Verify raw DB ciphertext is unreadable (contains no plaintext email or custom fields).
	var rawEmailCT, rawCFCT []byte
	var rawEmailHMAC string
	if err := tdb.SQL().QueryRowContext(ctx,
		`SELECT email_ct, email_hmac, custom_fields_ct FROM crm_contacts WHERE id = ?`, contact.ID,
	).Scan(&rawEmailCT, &rawEmailHMAC, &rawCFCT); err != nil {
		t.Fatalf("select raw contact: %v", err)
	}
	if bytes.Contains(rawEmailCT, []byte(secretEmail)) || bytes.Contains(rawEmailCT, []byte("example.com")) {
		t.Fatalf("raw email_ct leaked plaintext email!")
	}
	if bytes.Contains(rawCFCT, []byte("pro-secret-tier")) {
		t.Fatalf("raw custom_fields_ct leaked plaintext custom fields!")
	}
	if rawEmailHMAC == "" || strings.Contains(rawEmailHMAC, "example.com") {
		t.Fatalf("unexpected email_hmac = %q", rawEmailHMAC)
	}

	// Blind lookup via email_hmac works case-insensitively.
	found, ok, err := st.FindContactByEmailHMAC(ctx, "p1", "acct_1", "SENSITIVE.LEAD@EXAMPLE.COM")
	if err != nil || !ok || found.ID != contact.ID {
		t.Fatalf("FindContactByEmailHMAC = (%+v, %v, %v)", found, ok, err)
	}

	// ListContacts masks email by default and emits no leads_accessed audit entry.
	maskedPage, err := st.ListContacts(ctx, crm.ContactListFilter{
		PrincipalID:  "p1",
		AccountID:    "acct_1",
		IncludeEmail: false,
	})
	if err != nil || len(maskedPage.Contacts) != 1 {
		t.Fatalf("ListContacts(masked) = (%+v, %v)", maskedPage, err)
	}
	if maskedPage.Contacts[0].Email != "" {
		t.Fatalf("masked view leaked plaintext email %q", maskedPage.Contacts[0].Email)
	}
	if maskedPage.Contacts[0].EmailMasked != "s***@example.com" {
		t.Fatalf("EmailMasked = %q, want s***@example.com", maskedPage.Contacts[0].EmailMasked)
	}

	// ListContacts with include_email=true returns email and records audited access without PII.
	plainPage, err := st.ListContacts(ctx, crm.ContactListFilter{
		PrincipalID:  "p1",
		AccountID:    "acct_1",
		IncludeEmail: true,
		Actor:        "human:p1",
	})
	if err != nil || len(plainPage.Contacts) != 1 || plainPage.Contacts[0].Email != secretEmail {
		t.Fatalf("ListContacts(include_email) = (%+v, %v)", plainPage, err)
	}

	// CSV export neutralizes formula injection (=, +, -, @).
	csvOut, count, err := st.ExportContactsCSV(ctx, crm.ContactListFilter{
		PrincipalID:  "p1",
		AccountID:    "acct_1",
		IncludeEmail: true,
		Actor:        "human:p1",
	})
	if err != nil || count != 1 {
		t.Fatalf("ExportContactsCSV = (%d, %v)", count, err)
	}
	if !strings.Contains(csvOut, "'=CMD()") {
		t.Errorf("CSV did not neutralize =CMD(): %s", csvOut)
	}
	if !strings.Contains(csvOut, "'+formula-tag") {
		t.Errorf("CSV did not neutralize +formula-tag: %s", csvOut)
	}

	// Create session + pending outbox item for this contact to verify atomic GDPR erasure.
	flow, err := st.UpsertFlow(ctx, crm.Flow{
		PrincipalID: "p1",
		AccountID:   "acct_1",
		Name:        "GDPR Flow",
		TriggerKind: crm.TriggerDMKeyword,
		EntryNodeID: "n1",
		Enabled:     true,
	}, crm.DAG{Nodes: []crm.Node{{ID: "n1", Type: crm.NodeSend, Text: "hi"}}})
	if err != nil {
		t.Fatalf("UpsertFlow: %v", err)
	}
	sess, err := st.CreateSession(ctx, crm.Session{
		PrincipalID:   "p1",
		AccountID:     "acct_1",
		FlowID:        flow.ID,
		FlowVersion:   1,
		ContactID:     contact.ID,
		IGSID:         contact.IGSID,
		Status:        crm.SessionActive,
		CurrentNodeID: "n1",
		Vars:          map[string]string{"email": secretEmail},
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	obx, err := st.EnqueueOutbox(ctx, "p1", "acct_1", contact.ID, flow.ID, sess.ID, crm.OutboxEnqueueInput{
		IdempotencyKey: "gdpr_obx_1",
		URL:            "https://hooks.example.com/gdpr",
		Preset:         crm.PresetGeneric,
		PayloadPlain:   []byte(`{"email":"sensitive.lead@example.com"}`),
	})
	if err != nil {
		t.Fatalf("EnqueueOutbox: %v", err)
	}

	receipt, err := st.EraseContactGDPR(ctx, "p1", contact.ID, "human:p1")
	if err != nil {
		t.Fatalf("EraseContactGDPR: %v", err)
	}
	if receipt.SessionsScrubbed != 1 || receipt.OutboxCancelled != 1 {
		t.Fatalf("receipt = %+v, want 1 session scrubbed & 1 outbox cancelled", receipt)
	}

	// Verify contact and tags are gone.
	var cCount, tCount int
	_ = tdb.SQL().QueryRowContext(ctx, `SELECT COUNT(1) FROM crm_contacts WHERE id = ?`, contact.ID).Scan(&cCount)
	_ = tdb.SQL().QueryRowContext(ctx, `SELECT COUNT(1) FROM crm_contact_tags WHERE contact_id = ?`, contact.ID).Scan(&tCount)
	if cCount != 0 || tCount != 0 {
		t.Fatalf("contact/tags remained after GDPR erasure: contacts=%d tags=%d", cCount, tCount)
	}

	// Verify session is cancelled and vars_ct is NULL.
	var sessStatus string
	var varsCT []byte
	if err := tdb.SQL().QueryRowContext(ctx, `SELECT status, vars_ct FROM dm_sessions WHERE id = ?`, sess.ID).Scan(&sessStatus, &varsCT); err != nil {
		t.Fatalf("select session after erasure: %v", err)
	}
	if sessStatus != string(crm.SessionCancelled) || len(varsCT) != 0 {
		t.Fatalf("session not scrubbed: status=%q len(vars_ct)=%d", sessStatus, len(varsCT))
	}

	// Verify outbox item is cancelled and payload_ct is NULL.
	var obxStatus string
	var obxPayloadCT []byte
	if err := tdb.SQL().QueryRowContext(ctx, `SELECT status, payload_ct FROM crm_webhook_outbox WHERE id = ?`, obx.ID).Scan(&obxStatus, &obxPayloadCT); err != nil {
		t.Fatalf("select outbox after erasure: %v", err)
	}
	if obxStatus != string(crm.OutboxCancelled) || len(obxPayloadCT) != 0 {
		t.Fatalf("outbox not scrubbed: status=%q len(payload_ct)=%d", obxStatus, len(obxPayloadCT))
	}

	// Verify audit chain is intact and contains ZERO PII.
	n, badSeq, err := audit.Verify(ctx, tdb.DB)
	if err != nil || badSeq != 0 || n < 3 {
		t.Fatalf("audit.Verify = (n=%d, bad=%d, err=%v)", n, badSeq, err)
	}
	rows, err := tdb.SQL().QueryContext(ctx, `SELECT action, detail_json FROM audit_log`)
	if err != nil {
		t.Fatalf("query audit_log: %v", err)
	}
	defer func() { _ = rows.Close() }()
	sawErased := false
	for rows.Next() {
		var action, detail string
		if err := rows.Scan(&action, &detail); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(detail, secretEmail) || strings.Contains(detail, "CMD()") {
			t.Fatalf("PII leaked into audit_log (%s): %s", action, detail)
		}
		if action == crm.ActContactErased {
			sawErased = true
		}
	}
	if !sawErased {
		t.Fatal("missing crm.contact_erased audit entry")
	}
}
