package confirm

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	// ToolCodeTTL is the lifetime of an issued tool_code (STORY-05-07, OQ-11).
	ToolCodeTTL = 10 * time.Minute
	// ToolCodeMaxAttempts is the maximum failed verification attempts before lock (STORY-05-07, OQ-11).
	ToolCodeMaxAttempts = 5
	// ToolCodeLength is the number of RFC 4648 base32 characters in a tool_code.
	ToolCodeLength = 6

	// CodePepperVaultName is the vault secret name for the approval_codes hashing pepper.
	CodePepperVaultName = "confirm.approval_code_pepper"

	// ToolCodeWarning is the mandatory security warning for the tool_code channel (FR-037 AC3).
	ToolCodeWarning = "protects against accidents, not against a malicious agent"

	rfc4648Base32Alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	codeTimeLayout        = "2006-01-02T15:04:05.000000000Z"
)

// ToolCodeStore is an alias for Codes.
type ToolCodeStore = Codes

// Codes issues and verifies single-use local tool_code confirmation tokens stored hashed in SQLite.
type Codes struct {
	db       *store.DB
	clk      clock.Clock
	pepper   []byte
	registry *obs.SecretRegistry
}

// NewCodes constructs a Codes store backed by db, clk, pepper, and optional SecretRegistry.
// Generated codes are always registered in reg (if non-nil) and in obs.DefaultRegistry()
// so logs and JSON outputs redact them automatically.
func NewCodes(db *store.DB, clk clock.Clock, pepper []byte, reg *obs.SecretRegistry) *Codes {
	cp := make([]byte, len(pepper))
	copy(cp, pepper)
	return &Codes{
		db:       db,
		clk:      clk,
		pepper:   cp,
		registry: reg,
	}
}

// LoadOrCreateCodePepper loads the 32-byte approval_codes pepper from vault under CodePepperVaultName,
// or generates, seals, and persists a new 32-byte random pepper if absent.
func LoadOrCreateCodePepper(ctx context.Context, vault SecretVault) ([]byte, error) {
	return loadOrCreateVaultKey(ctx, vault, CodePepperVaultName)
}

// Issue generates a fresh 6-character RFC 4648 base32 code using crypto/rand, registers it
// in the SecretRegistry, persists only its peppered SHA-256 hash with a 10-minute TTL and
// attempts=0 (replacing any earlier code for op.ID), and returns the plaintext code for human display.
func (c *Codes) Issue(ctx context.Context, op OpMeta) (string, error) {
	if c == nil || c.db == nil || c.clk == nil || len(c.pepper) == 0 {
		return "", errs.New(errs.CodeInternal, "confirm codes store is not initialized")
	}
	if op.ID == "" {
		return "", errs.InvalidArgument("op_id", "operation id is required")
	}

	code, err := generateBase32Code(ToolCodeLength)
	if err != nil {
		return "", fmt.Errorf("confirm: generate tool code: %w", err)
	}

	// Register generated code so slog/JSON redaction scrubs it from every log or error surface.
	obs.DefaultRegistry().Register(code)
	if c.registry != nil && c.registry != obs.DefaultRegistry() {
		c.registry.Register(code)
	}

	codeHash := hashToolCode(c.pepper, op.ID, code)
	expiresAt := c.clk.Now().UTC().Add(ToolCodeTTL).Format(codeTimeLayout)

	const q = `
INSERT INTO approval_codes (op_id, code_hash, expires_at, attempts)
VALUES (?, ?, ?, 0)
ON CONFLICT(op_id) DO UPDATE SET
	code_hash  = excluded.code_hash,
	expires_at = excluded.expires_at,
	attempts   = 0`
	if _, err := c.db.SQL().ExecContext(ctx, q, op.ID, codeHash, expiresAt); err != nil {
		return "", fmt.Errorf("confirm: store approval code for %s: %w", op.ID, err)
	}
	return code, nil
}

// Verify validates code for op (case-insensitive, ignoring whitespace).
// On success it deletes the approval_codes row (single use) and returns a minted Approval
// with Channel()=="tool_code". On expiry, lock (>= 5 failed attempts), missing row, or mismatch,
// it returns an *errs.Error with code confirmation_code_invalid.
func (c *Codes) Verify(ctx context.Context, op OpMeta, code string) (Approval, error) {
	if c == nil || c.db == nil || c.clk == nil || len(c.pepper) == 0 {
		return Approval{}, errs.New(errs.CodeInternal, "confirm codes store is not initialized")
	}
	if op.ID == "" {
		return Approval{}, errs.New(errs.CodeConfirmationCodeInvalid, "confirmation code is invalid")
	}

	now := c.clk.Now().UTC()
	tx, err := c.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return Approval{}, fmt.Errorf("confirm: begin verify tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	var (
		storedHash   string
		expiresAtRaw string
		attempts     int
	)
	err = tx.QueryRowContext(ctx,
		`SELECT code_hash, expires_at, attempts FROM approval_codes WHERE op_id = ?`,
		op.ID,
	).Scan(&storedHash, &expiresAtRaw, &attempts)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Approval{}, errs.New(errs.CodeConfirmationCodeInvalid, "confirmation code is invalid or already used")
		}
		return Approval{}, fmt.Errorf("confirm: load approval code for %s: %w", op.ID, err)
	}

	expiresAt, err := time.Parse(time.RFC3339Nano, expiresAtRaw)
	if err != nil {
		return Approval{}, fmt.Errorf("confirm: parse approval code expiry for %s: %w", op.ID, err)
	}
	if !now.Before(expiresAt.UTC()) {
		if _, delErr := tx.ExecContext(ctx, `DELETE FROM approval_codes WHERE op_id = ?`, op.ID); delErr != nil {
			return Approval{}, fmt.Errorf("confirm: delete expired approval code for %s: %w", op.ID, delErr)
		}
		if commitErr := tx.Commit(); commitErr != nil {
			return Approval{}, fmt.Errorf("confirm: commit expired approval code delete: %w", commitErr)
		}
		committed = true
		return Approval{}, errs.New(errs.CodeConfirmationCodeInvalid, "confirmation code has expired")
	}

	if attempts >= ToolCodeMaxAttempts {
		return Approval{}, errs.New(
			errs.CodeConfirmationCodeInvalid,
			"confirmation code locked after too many failed attempts",
			errs.WithDetails{"attempts_left": 0},
		)
	}

	candidate := normalizeToolCode(code)
	candidateHash := hashToolCode(c.pepper, op.ID, candidate)
	if subtle.ConstantTimeCompare([]byte(candidateHash), []byte(storedHash)) != 1 {
		newAttempts := attempts + 1
		if _, updErr := tx.ExecContext(ctx,
			`UPDATE approval_codes SET attempts = ? WHERE op_id = ?`,
			newAttempts, op.ID,
		); updErr != nil {
			return Approval{}, fmt.Errorf("confirm: increment approval code attempts for %s: %w", op.ID, updErr)
		}
		if commitErr := tx.Commit(); commitErr != nil {
			return Approval{}, fmt.Errorf("confirm: commit approval code attempt: %w", commitErr)
		}
		committed = true
		left := ToolCodeMaxAttempts - newAttempts
		if left < 0 {
			left = 0
		}
		return Approval{}, errs.New(
			errs.CodeConfirmationCodeInvalid,
			"confirmation code is invalid",
			errs.WithDetails{"attempts_left": left},
		)
	}

	if _, delErr := tx.ExecContext(ctx, `DELETE FROM approval_codes WHERE op_id = ?`, op.ID); delErr != nil {
		return Approval{}, fmt.Errorf("confirm: consume approval code for %s: %w", op.ID, delErr)
	}
	if commitErr := tx.Commit(); commitErr != nil {
		return Approval{}, fmt.Errorf("confirm: commit approval code consumption: %w", commitErr)
	}
	committed = true

	return newApproval(op.ID, op.Digest, op.Principal, string(ChannelToolCode), now), nil
}

func generateBase32Code(length int) (string, error) {
	raw := make([]byte, length)
	if _, err := io.ReadFull(rand.Reader, raw); err != nil {
		return "", err
	}
	out := make([]byte, length)
	for i, b := range raw {
		// 32 is a power of 2, so masking the low 5 bits has zero modulo bias.
		out[i] = rfc4648Base32Alphabet[b&0x1f]
	}
	return string(out), nil
}

func normalizeToolCode(code string) string {
	var b strings.Builder
	b.Grow(len(code))
	for _, r := range code {
		if unicode.IsSpace(r) {
			continue
		}
		b.WriteRune(unicode.ToUpper(r))
	}
	return b.String()
}

func hashToolCode(pepper []byte, opID, normalizedCode string) string {
	h := sha256.New()
	_, _ = h.Write(pepper)
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(opID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(normalizedCode))
	return hex.EncodeToString(h.Sum(nil))
}
