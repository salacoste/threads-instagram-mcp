package confirm_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

var approvalURLPattern = regexp.MustCompile(`^https://mcp\.example\.test/approve/[A-Za-z0-9_-]{43}$`)

// T-12-01-1
// FR-086 AC1
func TestApprovalLinkToken_Format(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	reg := obs.NewSecretRegistry()

	// Deterministic reader case: exact 32-byte seed produces a 43-char base64url token and matching sha256 hex.
	seed := bytes.Repeat([]byte{0x42}, 32)
	detIssuer := confirm.NewLinkIssuer(db.DB, clk, "https://mcp.example.test/", reg, confirm.WithLinkRand(bytes.NewReader(seed)))

	op := domain.Operation{
		ID:            "op_det_1",
		PrincipalID:   "prn_0001",
		AccountID:     "acc_0001",
		Kind:          string(domain.KindPost),
		Phase:         domain.PREPARED,
		PayloadDigest: strings.Repeat("a", 64),
		ExpiresAt:     testkit.T0.Add(15 * time.Minute),
	}

	raw, urlStr, exp, err := detIssuer.Issue(ctx, op)
	if err != nil {
		t.Fatalf("Issue(det): %v", err)
	}
	if len(raw) != 43 {
		t.Fatalf("len(rawToken) = %d, want 43", len(raw))
	}
	if !approvalURLPattern.MatchString(urlStr) {
		t.Fatalf("approvalURL = %q, want match %s", urlStr, approvalURLPattern.String())
	}
	if !exp.Equal(testkit.T0.Add(15 * time.Minute)) {
		t.Fatalf("expiresAt = %v, want %v", exp, testkit.T0.Add(15*time.Minute))
	}
	wantHashSum := sha256.Sum256([]byte(raw))
	wantHash := hex.EncodeToString(wantHashSum[:])
	if gotHash := confirm.HashToken(raw); gotHash != wantHash {
		t.Fatalf("HashToken = %q, want %q", gotHash, wantHash)
	}

	// 1000 distinctness draws from crypto/rand.
	randIssuer := confirm.NewLinkIssuer(db.DB, clk, "https://mcp.example.test", reg)
	seen := make(map[string]struct{}, 1000)
	for i := 0; i < 1000; i++ {
		op.ID = "op_rand_" + hex.EncodeToString([]byte{byte(i >> 8), byte(i)})
		tok, u, _, err := randIssuer.Issue(ctx, op)
		if err != nil {
			t.Fatalf("Issue(%d): %v", i, err)
		}
		if len(tok) != 43 {
			t.Fatalf("draw %d: len(tok) = %d, want 43", i, len(tok))
		}
		if !approvalURLPattern.MatchString(u) {
			t.Fatalf("draw %d: url %q does not match pattern", i, u)
		}
		if _, dup := seen[tok]; dup {
			t.Fatalf("draw %d: duplicate token %q", i, tok)
		}
		seen[tok] = struct{}{}
	}
}

// T-12-01-2
// FR-086 AC1
func TestApprovalLinks_StoresOnlyHashAndOpExpiry(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	reg := obs.NewSecretRegistry()
	auditLog := audit.NewLog(db.DB, audit.WithClock(clk), audit.WithRegistry(reg))
	issuer := confirm.NewLinkIssuer(db.DB, clk, "https://mcp.example.test", reg, confirm.WithLinkAudit(auditLog))

	op := domain.Operation{
		ID:            "op_0001",
		PrincipalID:   "prn_0001",
		AccountID:     "acc_0001",
		Kind:          string(domain.KindPost),
		Phase:         domain.PREPARED,
		Version:       1,
		IntentJSON:    `{"text":"hello"}`,
		PayloadDigest: strings.Repeat("b", 64),
		PreviewText:   "hello",
		ExpiresAt:     testkit.T0.Add(15 * time.Minute),
		CreatedAt:     testkit.T0,
		UpdatedAt:     testkit.T0,
	}
	if err := db.Operations().Insert(ctx, op); err != nil {
		t.Fatalf("Insert op: %v", err)
	}

	rawToken, approvalURL, expiresAt, err := issuer.Issue(ctx, op)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if !expiresAt.Equal(op.ExpiresAt) {
		t.Fatalf("expiresAt = %v, want %v", expiresAt, op.ExpiresAt)
	}
	if !strings.HasSuffix(approvalURL, "/approve/"+rawToken) {
		t.Fatalf("approvalURL = %q, want suffix /approve/%s", approvalURL, rawToken)
	}

	// SecretRegistry must redact rawToken.
	if scrubbed := reg.RedactString("url=" + approvalURL); strings.Contains(scrubbed, rawToken) {
		t.Fatalf("SecretRegistry did not redact raw token: %q", scrubbed)
	}

	// Scan every column of approval_links and audit_log for rawToken.
	var storedHash, storedOpID, storedExp, storedUsed string
	if err := db.SQL().QueryRowContext(ctx,
		`SELECT token_hash, op_id, expires_at, used_at FROM approval_links WHERE op_id = ?`, op.ID,
	).Scan(&storedHash, &storedOpID, &storedExp, &storedUsed); err != nil {
		t.Fatalf("query approval_links: %v", err)
	}
	if storedHash != confirm.HashToken(rawToken) {
		t.Fatalf("stored token_hash = %q, want %q", storedHash, confirm.HashToken(rawToken))
	}
	for _, col := range []string{storedHash, storedOpID, storedExp, storedUsed} {
		if strings.Contains(col, rawToken) {
			t.Fatalf("approval_links column leaked raw token: %q", col)
		}
	}

	rows, err := db.SQL().QueryContext(ctx, `SELECT actor, action, target, op_id, detail_json FROM audit_log`)
	if err != nil {
		t.Fatalf("query audit_log: %v", err)
	}
	defer func() { _ = rows.Close() }()
	auditCount := 0
	for rows.Next() {
		var actor, action, target, opID, detail string
		if err := rows.Scan(&actor, &action, &target, &opID, &detail); err != nil {
			t.Fatalf("scan audit_log: %v", err)
		}
		auditCount++
		for _, col := range []string{actor, action, target, opID, detail} {
			if strings.Contains(col, rawToken) {
				t.Fatalf("audit_log column leaked raw token: %q", col)
			}
		}
	}
	if auditCount == 0 {
		t.Fatal("expected approval_link_issued audit entry, got 0")
	}

	// Lookup works and returns expected metadata.
	rec, err := issuer.Lookup(ctx, rawToken)
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	if rec.OpID != op.ID || !rec.UsedAt.IsZero() {
		t.Fatalf("Lookup = %+v, want op_id=%s and zero UsedAt", rec, op.ID)
	}

	// Foreign principal cannot consume.
	if _, err := issuer.Consume(ctx, rawToken, "prn_other", op); err == nil {
		t.Fatal("Consume by foreign principal succeeded, want error")
	} else if e, ok := errs.As(err); !ok || e.Code != errs.CodeConfirmationDenied {
		t.Fatalf("Consume by foreign principal err = %v, want confirmation_denied", err)
	}

	// Owning principal consumes once and receives a valid approval_link Approval.
	approval, err := issuer.Consume(ctx, rawToken, op.PrincipalID, op)
	if err != nil {
		t.Fatalf("Consume: %v", err)
	}
	if !approval.Valid() {
		t.Fatal("Approval.Valid() = false, want true")
	}
	if approval.Channel() != string(confirm.ChannelApprovalLink) {
		t.Errorf("Approval.Channel() = %q, want %q", approval.Channel(), confirm.ChannelApprovalLink)
	}
	if approval.OpID() != op.ID || approval.Digest() != op.PayloadDigest || approval.Principal() != op.PrincipalID {
		t.Errorf("Approval mismatch: %+v", approval)
	}

	// Second Consume fails with CodeApprovalUsed.
	if _, err := issuer.Consume(ctx, rawToken, op.PrincipalID, op); err == nil {
		t.Fatal("second Consume succeeded, want approval_used")
	} else if e, ok := errs.As(err); !ok || e.Code != errs.CodeApprovalUsed {
		t.Fatalf("second Consume err = %v, want approval_used", err)
	}

	// Expired link fails with CodeApprovalExpired (also tests fallback 15m TTL when op.ExpiresAt is zero).
	op2 := op
	op2.ID = "op_0002"
	op2.ExpiresAt = time.Time{}
	if err := db.Operations().Insert(ctx, op2); err != nil {
		t.Fatalf("Insert op2: %v", err)
	}
	raw2, _, exp2, err := issuer.Issue(ctx, op2)
	if err != nil {
		t.Fatalf("Issue op2: %v", err)
	}
	if !exp2.Equal(testkit.T0.Add(15 * time.Minute)) {
		t.Fatalf("fallback expiresAt = %v, want T0+15m", exp2)
	}
	clk.Advance(15 * time.Minute)
	if _, err := issuer.Consume(ctx, raw2, op2.PrincipalID, op2); err == nil {
		t.Fatal("Consume after expiry succeeded, want approval_expired")
	} else if e, ok := errs.As(err); !ok || e.Code != errs.CodeApprovalExpired {
		t.Fatalf("Consume after expiry err = %v, want approval_expired", err)
	}

	// SealApproved / OpenApproved round-trip preserves channel and rejects tampering.
	codec := confirm.NewStateCodec(bytes.Repeat([]byte{0x77}, 32))
	grant, err := confirm.SealApproved(&codec, approval, op)
	if err != nil {
		t.Fatalf("SealApproved: %v", err)
	}
	opened, err := confirm.OpenApproved(&codec, grant, op, testkit.T0.Add(time.Minute))
	if err != nil {
		t.Fatalf("OpenApproved: %v", err)
	}
	if !opened.Valid() || opened.Channel() != string(confirm.ChannelApprovalLink) || opened.OpID() != op.ID {
		t.Fatalf("OpenApproved = %+v, want valid approval_link for %s", opened, op.ID)
	}
	badGrant := confirm.ScheduledGrant(string(grant) + "A")
	if _, err := confirm.OpenApproved(&codec, badGrant, op, testkit.T0.Add(time.Minute)); err == nil {
		t.Fatal("OpenApproved accepted tampered grant")
	}
}
