package confirm_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func testPepper() []byte {
	return []byte("pepper-0123456789abcdef012345678")
}

// T-05-07-3
// FR-037 AC2
func TestApprovalCodes_TTL10Min(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	reg := obs.NewSecretRegistry()
	codes := confirm.NewCodes(db.DB, clk, testPepper(), reg)

	op1 := confirm.OpMeta{
		ID:        "op_0001",
		Digest:    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Principal: "p1",
		Preview:   "Publish hello",
		ExpiresAt: testkit.T0.Add(15 * time.Minute),
	}

	code1, err := codes.Issue(ctx, op1)
	if err != nil {
		t.Fatalf("Issue(op_0001) = %v", err)
	}

	// Generated code must be registered in SecretRegistry so logs/JSON scrub it.
	if scrubbed := reg.RedactString("code=" + code1); strings.Contains(scrubbed, code1) {
		t.Fatalf("SecretRegistry did not redact issued code %q: got %q", code1, scrubbed)
	}

	// At T0 + 9m59s, Verify succeeds (case-insensitive and space-insensitive).
	clk.Advance(9*time.Minute + 59*time.Second)
	spacedLower := strings.ToLower(code1[:3]) + " " + strings.ToLower(code1[3:])
	approval, err := codes.Verify(ctx, op1, spacedLower)
	if err != nil {
		t.Fatalf("Verify at T0+9m59s = %v", err)
	}
	if !approval.Valid() {
		t.Fatal("Approval.Valid() = false, want true")
	}
	if approval.Channel() != string(confirm.ChannelToolCode) {
		t.Errorf("Approval.Channel() = %q, want tool_code", approval.Channel())
	}
	if approval.OpID() != op1.ID || approval.Digest() != op1.Digest || approval.Principal() != op1.Principal {
		t.Errorf("Approval fields mismatch: op=%q digest=%q principal=%q", approval.OpID(), approval.Digest(), approval.Principal())
	}

	// Reusing the same code fails because Verify deletes the row.
	if _, err := codes.Verify(ctx, op1, code1); err == nil {
		t.Fatal("second Verify with same code succeeded, want confirmation_code_invalid")
	} else if e, ok := errs.As(err); !ok || e.Code != errs.CodeConfirmationCodeInvalid {
		t.Fatalf("second Verify error = %v, want confirmation_code_invalid", err)
	}

	// Second fresh code: Verify at exactly T0_issue + 10m returns confirmation_code_invalid.
	op2 := op1
	op2.ID = "op_0002"
	code2, err := codes.Issue(ctx, op2)
	if err != nil {
		t.Fatalf("Issue(op_0002) = %v", err)
	}
	clk.Advance(10 * time.Minute)
	_, err = codes.Verify(ctx, op2, code2)
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeConfirmationCodeInvalid {
		t.Fatalf("Verify at +10m = %v, want confirmation_code_invalid", err)
	}
}

// T-05-07-4
// FR-037 AC2
func TestApprovalCodes_FiveAttemptsThenLocked(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	codes := confirm.NewCodes(db.DB, clk, testPepper(), obs.NewSecretRegistry())

	op := confirm.OpMeta{
		ID:        "op_0001",
		Digest:    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Principal: "p1",
		Preview:   "Publish hello",
		ExpiresAt: testkit.T0.Add(15 * time.Minute),
	}
	goodCode, err := codes.Issue(ctx, op)
	if err != nil {
		t.Fatalf("Issue = %v", err)
	}

	wrongCode := "AAAAAA"
	if goodCode == wrongCode {
		wrongCode = "BBBBBB"
	}

	for attempt := 1; attempt <= 5; attempt++ {
		_, err := codes.Verify(ctx, op, wrongCode)
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeConfirmationCodeInvalid {
			t.Fatalf("wrong attempt %d: err = %v, want confirmation_code_invalid", attempt, err)
		}
		wantLeft := 5 - attempt
		gotLeft, ok := e.Details["attempts_left"].(int)
		if !ok || gotLeft != wantLeft {
			t.Errorf("wrong attempt %d: details.attempts_left = %#v, want %d", attempt, e.Details["attempts_left"], wantLeft)
		}
	}

	// 6th call with the CORRECT code still fails because the code is locked.
	approval, err := codes.Verify(ctx, op, goodCode)
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeConfirmationCodeInvalid {
		t.Fatalf("6th attempt with correct code: err = %v, want confirmation_code_invalid", err)
	}
	if approval.Valid() {
		t.Fatal("locked Verify returned a valid Approval")
	}
}
