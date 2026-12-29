package crm

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
)

// EmailHMAC computes hex(HMAC-SHA256(pepper, lower(trimmed(email)))) for blind email indexing.
func EmailHMAC(pepper []byte, email string) string {
	norm := strings.ToLower(strings.TrimSpace(email))
	if norm == "" || len(pepper) == 0 {
		return ""
	}
	mac := hmac.New(sha256.New, pepper)
	mac.Write([]byte(norm))
	return hex.EncodeToString(mac.Sum(nil))
}

// NeutralizeCSVCell prefixes spreadsheet formula triggers (=, +, -, @, tab, CR) with a
// leading single quote to mitigate CSV formula injection (FR-321 AC3).
func NeutralizeCSVCell(s string) string {
	if s == "" {
		return ""
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	trimmed := strings.TrimLeft(s, " ")
	if len(trimmed) > 0 {
		switch trimmed[0] {
		case '=', '+', '-', '@', '\t', '\r':
			return "'" + s
		}
	}
	return s
}

// ContactUpsert describes fields to create or update in crm_contacts.
type ContactUpsert struct {
	PrincipalID   string
	AccountID     string
	IGSID         string
	Username      string
	Email         string
	CustomFields  map[string]string
	ConsentAt     time.Time
	ConsentSource string
	ConsentFlowID string
}

// UpsertContact creates or updates a contact keyed by (principal_id, account_id, igsid).
// Email and custom fields are sealed via internal/secrets.Envelope with per-record AAD.
func (s *Store) UpsertContact(ctx context.Context, in ContactUpsert) (Contact, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return Contact{}, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	pid := strings.TrimSpace(in.PrincipalID)
	aid := strings.TrimSpace(in.AccountID)
	igsid := strings.TrimSpace(in.IGSID)
	if pid == "" || aid == "" || igsid == "" {
		return Contact{}, errs.InvalidArgument("contact", "principal_id, account_id, and igsid are required")
	}

	now := s.now()
	nowStr := formatTime(now)

	// Look up existing contact ID so AAD stays bound to the stable contact ID.
	var existingID string
	err := s.db.SQL().QueryRowContext(ctx, `
SELECT id FROM crm_contacts
WHERE principal_id = ? AND account_id = ? AND igsid = ?`, pid, aid, igsid).Scan(&existingID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Contact{}, fmt.Errorf("crm: lookup contact: %w", err)
	}

	contactID := existingID
	isNew := contactID == ""
	if isNew {
		contactID = s.ids.New("ctc")
	}

	var (
		emailCT        []byte
		emailHMACVal   string
		customFieldsCT []byte
		kekID          string
		consentAtStr   string
	)
	if trimmedEmail := strings.TrimSpace(in.Email); trimmedEmail != "" {
		normEmail, ok := ValidateEmail(trimmedEmail)
		if !ok {
			return Contact{}, errs.InvalidArgument("email", "invalid email address")
		}
		env, err := s.requireEnvelope()
		if err != nil {
			return Contact{}, err
		}
		pepper, err := s.emailPepper(ctx)
		if err != nil {
			return Contact{}, err
		}
		emailCT, err = env.Seal(ctx, []byte(normEmail), contactEmailAAD(contactID))
		if err != nil {
			return Contact{}, err
		}
		kekID, _ = secrets.ExtractKEKID(emailCT)
		emailHMACVal = EmailHMAC(pepper, normEmail)
		if !in.ConsentAt.IsZero() {
			consentAtStr = formatTime(in.ConsentAt)
		} else {
			consentAtStr = nowStr
		}
	}
	if len(in.CustomFields) > 0 {
		env, err := s.requireEnvelope()
		if err != nil {
			return Contact{}, err
		}
		rawCF, err := json.Marshal(in.CustomFields)
		if err != nil {
			return Contact{}, fmt.Errorf("crm: marshal custom_fields: %w", err)
		}
		customFieldsCT, err = env.Seal(ctx, rawCF, contactFieldsAAD(contactID))
		if err != nil {
			return Contact{}, err
		}
		if kekID == "" {
			kekID, _ = secrets.ExtractKEKID(customFieldsCT)
		}
	}

	if isNew {
		_, err = s.db.SQL().ExecContext(ctx, `
INSERT INTO crm_contacts (
	id, principal_id, account_id, igsid, username,
	email_ct, email_hmac, custom_fields_ct, kek_id,
	consent_at, consent_source, consent_flow_id,
	created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(principal_id, account_id, igsid) DO UPDATE SET
	username = CASE WHEN excluded.username <> '' THEN excluded.username ELSE crm_contacts.username END,
	updated_at = excluded.updated_at`,
			contactID, pid, aid, igsid, strings.TrimSpace(in.Username),
			emailCT, emailHMACVal, customFieldsCT, kekID,
			consentAtStr, strings.TrimSpace(in.ConsentSource), strings.TrimSpace(in.ConsentFlowID),
			nowStr, nowStr,
		)
		if err != nil {
			return Contact{}, fmt.Errorf("crm: insert contact: %w", err)
		}
		// Re-read canonical ID in case a concurrent insert won ON CONFLICT.
		_ = s.db.SQL().QueryRowContext(ctx, `
SELECT id FROM crm_contacts
WHERE principal_id = ? AND account_id = ? AND igsid = ?`, pid, aid, igsid).Scan(&contactID)
	} else {
		_, err = s.db.SQL().ExecContext(ctx, `
UPDATE crm_contacts
SET username = CASE WHEN ? <> '' THEN ? ELSE username END,
    email_ct = COALESCE(?, email_ct),
    email_hmac = CASE WHEN ? <> '' THEN ? ELSE email_hmac END,
    custom_fields_ct = COALESCE(?, custom_fields_ct),
    kek_id = CASE WHEN ? <> '' THEN ? ELSE kek_id END,
    consent_at = CASE WHEN ? <> '' THEN ? ELSE consent_at END,
    consent_source = CASE WHEN ? <> '' THEN ? ELSE consent_source END,
    consent_flow_id = CASE WHEN ? <> '' THEN ? ELSE consent_flow_id END,
    updated_at = ?
WHERE id = ? AND principal_id = ?`,
			strings.TrimSpace(in.Username), strings.TrimSpace(in.Username),
			emailCT,
			emailHMACVal, emailHMACVal,
			customFieldsCT,
			kekID, kekID,
			consentAtStr, consentAtStr,
			strings.TrimSpace(in.ConsentSource), strings.TrimSpace(in.ConsentSource),
			strings.TrimSpace(in.ConsentFlowID), strings.TrimSpace(in.ConsentFlowID),
			nowStr, contactID, pid,
		)
		if err != nil {
			return Contact{}, fmt.Errorf("crm: update contact: %w", err)
		}
	}

	return s.loadContactInternal(ctx, pid, contactID)
}

// AddContactTag adds a tag to a contact owned by principalID.
func (s *Store) AddContactTag(ctx context.Context, principalID, contactID, tag string) error {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	pid := strings.TrimSpace(principalID)
	cid := strings.TrimSpace(contactID)
	tg := strings.TrimSpace(tag)
	if pid == "" || cid == "" || tg == "" {
		return errs.InvalidArgument("tag", "principal_id, contact_id, and tag are required")
	}
	var exists int
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(1) FROM crm_contacts WHERE id = ? AND principal_id = ?`, cid, pid).Scan(&exists); err != nil {
		return fmt.Errorf("crm: verify contact owner: %w", err)
	}
	if exists == 0 {
		return errs.New(errs.CodeNotFound, "crm contact not found")
	}
	_, err := s.db.SQL().ExecContext(ctx, `
INSERT INTO crm_contact_tags (contact_id, principal_id, tag, created_at)
VALUES (?, ?, ?, ?)
ON CONFLICT(contact_id, tag) DO NOTHING`, cid, pid, tg, formatTime(s.now()))
	if err != nil {
		return fmt.Errorf("crm: add contact tag: %w", err)
	}
	return nil
}

// RemoveContactTag removes a tag from a contact owned by principalID.
func (s *Store) RemoveContactTag(ctx context.Context, principalID, contactID, tag string) error {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	_, err := s.db.SQL().ExecContext(ctx, `
DELETE FROM crm_contact_tags WHERE contact_id = ? AND principal_id = ? AND tag = ?`,
		strings.TrimSpace(contactID), strings.TrimSpace(principalID), strings.TrimSpace(tag))
	if err != nil {
		return fmt.Errorf("crm: remove contact tag: %w", err)
	}
	return nil
}

// GetContact loads one contact scoped to principalID. When includeEmail is true, emits a
// PII-free crm.leads_accessed audit record.
func (s *Store) GetContact(ctx context.Context, principalID, contactID string, includeEmail bool, actor string) (ContactView, error) {
	c, err := s.loadContactInternal(ctx, principalID, contactID)
	if err != nil {
		return ContactView{}, err
	}
	if includeEmail && s.auditLog != nil {
		_, _ = s.auditLog.Append(ctx, audit.Entry{
			At:          s.now(),
			PrincipalID: principalID,
			Actor:       nonEmptyActor(actor, principalID),
			Action:      ActLeadsAccessed,
			Target:      c.AccountID,
			Detail: map[string]any{
				"contact_id":    c.ID,
				"count":         1,
				"include_email": true,
				"format":        "json",
			},
		})
	}
	return toContactView(c, includeEmail), nil
}

// FindContactByEmailHMAC looks up a contact using the blind HMAC index without scanning plaintext.
func (s *Store) FindContactByEmailHMAC(ctx context.Context, principalID, accountID, email string) (Contact, bool, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return Contact{}, false, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	pepper, err := s.emailPepper(ctx)
	if err != nil {
		return Contact{}, false, err
	}
	h := EmailHMAC(pepper, email)
	if h == "" {
		return Contact{}, false, nil
	}
	var cid string
	err = s.db.SQL().QueryRowContext(ctx, `
SELECT id FROM crm_contacts
WHERE principal_id = ? AND account_id = ? AND email_hmac = ?
LIMIT 1`, strings.TrimSpace(principalID), strings.TrimSpace(accountID), h).Scan(&cid)
	if errors.Is(err, sql.ErrNoRows) {
		return Contact{}, false, nil
	}
	if err != nil {
		return Contact{}, false, fmt.Errorf("crm: lookup contact by email_hmac: %w", err)
	}
	c, err := s.loadContactInternal(ctx, principalID, cid)
	if err != nil {
		return Contact{}, false, err
	}
	return c, true, nil
}

// ContactListFilter configures ListContacts and ExportContactsCSV.
type ContactListFilter struct {
	PrincipalID  string
	AccountID    string
	Tag          string
	HasEmail     *bool
	ConsentOnly  bool
	IncludeEmail bool
	Limit        int
	Cursor       string
	Actor        string
	Format       string // "json" | "csv"
}

// ContactPage is one keyset-paginated slice of contacts.
type ContactPage struct {
	Contacts   []ContactView `json:"contacts"`
	NextCursor string        `json:"next_cursor,omitempty"`
}

type contactCursor struct {
	CreatedAt string `json:"c"`
	ID        string `json:"i"`
}

func encodeContactCursor(createdAt, id string) string {
	b, _ := json.Marshal(contactCursor{CreatedAt: createdAt, ID: id})
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeContactCursor(raw string) (contactCursor, error) {
	if strings.TrimSpace(raw) == "" {
		return contactCursor{}, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil {
		return contactCursor{}, errs.InvalidArgument("cursor", "invalid cursor")
	}
	var cur contactCursor
	if err := json.Unmarshal(b, &cur); err != nil || cur.CreatedAt == "" || cur.ID == "" {
		return contactCursor{}, errs.InvalidArgument("cursor", "invalid cursor")
	}
	return cur, nil
}

// ListContacts returns principal-scoped CRM leads. Emails are masked by default; when
// IncludeEmail is true, plaintext emails are returned and a PII-free crm.leads_accessed
// audit entry is recorded (FR-321).
func (s *Store) ListContacts(ctx context.Context, filter ContactListFilter) (ContactPage, error) {
	contacts, nextCursor, err := s.queryContacts(ctx, filter)
	if err != nil {
		return ContactPage{}, err
	}
	views := make([]ContactView, 0, len(contacts))
	for _, c := range contacts {
		views = append(views, toContactView(c, filter.IncludeEmail))
	}

	if filter.IncludeEmail && s.auditLog != nil {
		format := strings.TrimSpace(filter.Format)
		if format == "" {
			format = "json"
		}
		_, _ = s.auditLog.Append(ctx, audit.Entry{
			At:          s.now(),
			PrincipalID: filter.PrincipalID,
			Actor:       nonEmptyActor(filter.Actor, filter.PrincipalID),
			Action:      ActLeadsAccessed,
			Target:      filter.AccountID,
			Detail: map[string]any{
				"count":         len(views),
				"include_email": true,
				"format":        format,
				"tag":           strings.TrimSpace(filter.Tag),
			},
		})
	}
	return ContactPage{
		Contacts:   views,
		NextCursor: nextCursor,
	}, nil
}

// ExportContactsCSV renders matching contacts as RFC 4180 CSV with formula-injection
// neutralization on every user-controlled cell (FR-321 AC3).
func (s *Store) ExportContactsCSV(ctx context.Context, filter ContactListFilter) (string, int, error) {
	if filter.Limit <= 0 {
		filter.Limit = 200
	}
	contacts, _, err := s.queryContacts(ctx, filter)
	if err != nil {
		return "", 0, err
	}

	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	header := []string{
		"contact_id",
		"account_id",
		"igsid",
		"username",
		"email",
		"tags",
		"consent_at",
		"consent_source",
		"consent_flow_id",
		"created_at",
	}
	if err := w.Write(header); err != nil {
		return "", 0, fmt.Errorf("crm: write csv header: %w", err)
	}
	for _, c := range contacts {
		emailVal := c.EmailMasked
		if filter.IncludeEmail {
			emailVal = c.Email
		}
		row := []string{
			NeutralizeCSVCell(c.ID),
			NeutralizeCSVCell(c.AccountID),
			NeutralizeCSVCell(c.IGSID),
			NeutralizeCSVCell(c.Username),
			NeutralizeCSVCell(emailVal),
			NeutralizeCSVCell(strings.Join(c.Tags, ";")),
			NeutralizeCSVCell(c.ConsentAt),
			NeutralizeCSVCell(c.ConsentSource),
			NeutralizeCSVCell(c.ConsentFlowID),
			NeutralizeCSVCell(c.CreatedAt),
		}
		if err := w.Write(row); err != nil {
			return "", 0, fmt.Errorf("crm: write csv row: %w", err)
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return "", 0, fmt.Errorf("crm: flush csv: %w", err)
	}

	if s.auditLog != nil {
		_, _ = s.auditLog.Append(ctx, audit.Entry{
			At:          s.now(),
			PrincipalID: filter.PrincipalID,
			Actor:       nonEmptyActor(filter.Actor, filter.PrincipalID),
			Action:      ActLeadsAccessed,
			Target:      filter.AccountID,
			Detail: map[string]any{
				"count":         len(contacts),
				"include_email": filter.IncludeEmail,
				"format":        "csv",
				"tag":           strings.TrimSpace(filter.Tag),
			},
		})
	}
	return buf.String(), len(contacts), nil
}

// EraseContactGDPR atomically executes GDPR Right-to-Erasure for contactID under principalID:
//   - Hard-deletes crm_contacts (and cascades/deletes crm_contact_tags)
//   - Cancels and nullifies vars_ct on all dm_sessions belonging to the contact
//   - Cancels pending/delivering crm_webhook_outbox items and nullifies payload_ct on all outbox items for the contact
//   - Appends a PII-free crm.contact_erased audit entry in the exact same SQL transaction (FR-321 AC3)
func (s *Store) EraseContactGDPR(ctx context.Context, principalID, contactID, actor string) (ErasureReceipt, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return ErasureReceipt{}, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	pid := strings.TrimSpace(principalID)
	cid := strings.TrimSpace(contactID)
	if pid == "" || cid == "" {
		return ErasureReceipt{}, errs.InvalidArgument("contact_id", "principal_id and contact_id are required")
	}

	now := s.now()
	nowStr := formatTime(now)

	tx, err := s.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return ErasureReceipt{}, fmt.Errorf("crm: begin gdpr erasure tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if err := s.db.SerializeWrite(ctx, tx, "crm_gdpr:"+pid); err != nil {
		return ErasureReceipt{}, err
	}

	var accountID string
	err = tx.QueryRowContext(ctx, `
SELECT account_id FROM crm_contacts WHERE id = ? AND principal_id = ?`, cid, pid).Scan(&accountID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErasureReceipt{}, errs.New(errs.CodeNotFound, "crm contact not found")
	}
	if err != nil {
		return ErasureReceipt{}, fmt.Errorf("crm: load contact for erasure: %w", err)
	}

	// Explicit tag cleanup + hard contact delete (also cascades FK).
	if _, err := tx.ExecContext(ctx, `DELETE FROM crm_contact_tags WHERE contact_id = ? AND principal_id = ?`, cid, pid); err != nil {
		return ErasureReceipt{}, fmt.Errorf("crm: delete contact tags: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM crm_contacts WHERE id = ? AND principal_id = ?`, cid, pid); err != nil {
		return ErasureReceipt{}, fmt.Errorf("crm: delete contact: %w", err)
	}

	// Cancel and scrub all session encrypted vars for this contact.
	sessRes, err := tx.ExecContext(ctx, `
UPDATE dm_sessions
SET status = CASE WHEN status IN ('awaiting_first_reply', 'active', 'delayed') THEN ? ELSE status END,
    vars_ct = NULL,
    kek_id = '',
    updated_at = ?,
    version = version + 1
WHERE contact_id = ? AND principal_id = ?`,
		string(SessionCancelled), nowStr, cid, pid,
	)
	if err != nil {
		return ErasureReceipt{}, fmt.Errorf("crm: scrub sessions on erasure: %w", err)
	}
	sessionsScrubbed, _ := sessRes.RowsAffected()

	// Cancel pending/delivering outbox items and scrub payload_ct across all outbox rows for this contact.
	outboxRes, err := tx.ExecContext(ctx, `
UPDATE crm_webhook_outbox
SET status = CASE WHEN status IN ('pending', 'delivering') THEN ? ELSE status END,
    payload_ct = NULL,
    kek_id = '',
    lease_owner = '',
    lease_until = '',
    updated_at = ?
WHERE contact_id = ? AND principal_id = ?`,
		string(OutboxCancelled), nowStr, cid, pid,
	)
	if err != nil {
		return ErasureReceipt{}, fmt.Errorf("crm: scrub outbox on erasure: %w", err)
	}
	outboxCancelled, _ := outboxRes.RowsAffected()

	// Append PII-free erasure audit record atomically inside the same transaction.
	if s.auditLog != nil {
		if _, err := s.auditLog.AppendTx(ctx, tx, audit.Entry{
			At:          now,
			PrincipalID: pid,
			Actor:       nonEmptyActor(actor, pid),
			Action:      ActContactErased,
			Target:      accountID,
			Detail: map[string]any{
				"contact_id":        cid,
				"sessions_scrubbed": sessionsScrubbed,
				"outbox_cancelled":  outboxCancelled,
			},
		}); err != nil {
			return ErasureReceipt{}, fmt.Errorf("crm: append erasure audit: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return ErasureReceipt{}, fmt.Errorf("crm: commit gdpr erasure: %w", err)
	}
	committed = true

	return ErasureReceipt{
		ContactID:        cid,
		AccountID:        accountID,
		SessionsScrubbed: sessionsScrubbed,
		OutboxCancelled:  outboxCancelled,
		ErasedAt:         nowStr,
	}, nil
}

func (s *Store) queryContacts(ctx context.Context, filter ContactListFilter) ([]Contact, string, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return nil, "", errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	pid := strings.TrimSpace(filter.PrincipalID)
	if pid == "" {
		return nil, "", errs.InvalidArgument("principal_id", "principal_id is required")
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	cur, err := decodeContactCursor(filter.Cursor)
	if err != nil {
		return nil, "", err
	}

	var (
		where []string
		args  []any
	)
	where = append(where, "c.principal_id = ?")
	args = append(args, pid)

	if aid := strings.TrimSpace(filter.AccountID); aid != "" {
		where = append(where, "c.account_id = ?")
		args = append(args, aid)
	}
	if tg := strings.TrimSpace(filter.Tag); tg != "" {
		where = append(where, "EXISTS (SELECT 1 FROM crm_contact_tags t WHERE t.contact_id = c.id AND t.principal_id = c.principal_id AND t.tag = ?)")
		args = append(args, tg)
	}
	if filter.HasEmail != nil {
		if *filter.HasEmail {
			where = append(where, "c.email_ct IS NOT NULL")
		} else {
			where = append(where, "c.email_ct IS NULL")
		}
	}
	if filter.ConsentOnly {
		where = append(where, "c.consent_at <> ''")
	}
	if cur.CreatedAt != "" {
		where = append(where, "(c.created_at < ? OR (c.created_at = ? AND c.id < ?))")
		args = append(args, cur.CreatedAt, cur.CreatedAt, cur.ID)
	}

	args = append(args, limit+1)
	query := fmt.Sprintf(`
SELECT c.id, c.principal_id, c.account_id, c.igsid, c.username,
       c.email_ct, c.email_hmac, c.custom_fields_ct,
       c.consent_at, c.consent_source, c.consent_flow_id,
       c.created_at, c.updated_at
FROM crm_contacts c
WHERE %s
ORDER BY c.created_at DESC, c.id DESC
LIMIT ?`, strings.Join(where, " AND "))

	rows, err := s.db.SQL().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, "", fmt.Errorf("crm: query contacts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]Contact, 0, limit)
	for rows.Next() {
		c, scanErr := s.scanContactRow(ctx, rows)
		if scanErr != nil {
			return nil, "", fmt.Errorf("crm: scan contact: %w", scanErr)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, "", fmt.Errorf("crm: iterate contacts: %w", err)
	}

	var nextCursor string
	if len(out) > limit {
		last := out[limit-1]
		nextCursor = encodeContactCursor(last.CreatedAt, last.ID)
		out = out[:limit]
	}

	for i := range out {
		tags, err := s.loadContactTags(ctx, pid, out[i].ID)
		if err != nil {
			return nil, "", err
		}
		out[i].Tags = tags
	}
	return out, nextCursor, nil
}

func (s *Store) loadContactInternal(ctx context.Context, principalID, contactID string) (Contact, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return Contact{}, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	pid := strings.TrimSpace(principalID)
	cid := strings.TrimSpace(contactID)
	c, err := s.scanContactRow(ctx, s.db.SQL().QueryRowContext(ctx, `
SELECT id, principal_id, account_id, igsid, username,
       email_ct, email_hmac, custom_fields_ct,
       consent_at, consent_source, consent_flow_id,
       created_at, updated_at
FROM crm_contacts
WHERE id = ? AND principal_id = ?`, cid, pid))
	if errors.Is(err, sql.ErrNoRows) {
		return Contact{}, errs.New(errs.CodeNotFound, "crm contact not found")
	}
	if err != nil {
		return Contact{}, fmt.Errorf("crm: load contact: %w", err)
	}
	tags, err := s.loadContactTags(ctx, pid, c.ID)
	if err != nil {
		return Contact{}, err
	}
	c.Tags = tags
	return c, nil
}

func (s *Store) loadContactTags(ctx context.Context, principalID, contactID string) ([]string, error) {
	rows, err := s.db.SQL().QueryContext(ctx, `
SELECT tag FROM crm_contact_tags
WHERE contact_id = ? AND principal_id = ?
ORDER BY tag ASC`, contactID, principalID)
	if err != nil {
		return nil, fmt.Errorf("crm: load contact tags: %w", err)
	}
	defer func() { _ = rows.Close() }()

	tags := make([]string, 0)
	for rows.Next() {
		var tg string
		if err := rows.Scan(&tg); err != nil {
			return nil, err
		}
		tags = append(tags, tg)
	}
	sort.Strings(tags)
	return tags, rows.Err()
}

func (s *Store) scanContactRow(ctx context.Context, sc rowScanner) (Contact, error) {
	var (
		c              Contact
		emailCT        []byte
		customFieldsCT []byte
	)
	if err := sc.Scan(
		&c.ID, &c.PrincipalID, &c.AccountID, &c.IGSID, &c.Username,
		&emailCT, &c.EmailHMAC, &customFieldsCT,
		&c.ConsentAt, &c.ConsentSource, &c.ConsentFlowID,
		&c.CreatedAt, &c.UpdatedAt,
	); err != nil {
		return Contact{}, err
	}
	if len(emailCT) > 0 {
		c.HasEmail = true
		if s.env != nil {
			plain, err := s.env.Open(ctx, emailCT, contactEmailAAD(c.ID))
			if err != nil {
				return Contact{}, fmt.Errorf("crm: decrypt contact email: %w", err)
			}
			c.Email = string(plain)
			c.EmailMasked = MaskEmail(c.Email)
		} else {
			c.EmailMasked = "***"
		}
	}
	if len(customFieldsCT) > 0 && s.env != nil {
		plain, err := s.env.Open(ctx, customFieldsCT, contactFieldsAAD(c.ID))
		if err != nil {
			return Contact{}, fmt.Errorf("crm: decrypt contact custom_fields: %w", err)
		}
		if len(plain) > 0 {
			c.CustomFields = make(map[string]string)
			_ = json.Unmarshal(plain, &c.CustomFields)
		}
	}
	c.Tags = []string{}
	return c, nil
}

func toContactView(c Contact, includeEmail bool) ContactView {
	tags := c.Tags
	if tags == nil {
		tags = []string{}
	}
	v := ContactView{
		ID:            c.ID,
		AccountID:     c.AccountID,
		IGSID:         c.IGSID,
		Username:      c.Username,
		HasEmail:      c.HasEmail,
		EmailMasked:   c.EmailMasked,
		CustomFields:  c.CustomFields,
		Tags:          tags,
		ConsentAt:     c.ConsentAt,
		ConsentSource: c.ConsentSource,
		ConsentFlowID: c.ConsentFlowID,
		CreatedAt:     c.CreatedAt,
		UpdatedAt:     c.UpdatedAt,
	}
	if includeEmail {
		v.Email = c.Email
	}
	return v
}

func nonEmptyActor(actor, fallback string) string {
	if a := strings.TrimSpace(actor); a != "" {
		return a
	}
	if f := strings.TrimSpace(fallback); f != "" {
		return f
	}
	return "local"
}
