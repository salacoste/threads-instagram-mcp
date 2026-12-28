package testkit

import (
	"context"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
)

// ApproveViaToolCode issues a confirmation code through codes and verifies it through
// the real tool_code channel to obtain a genuine confirm.Approval (OQ-A10, FR-034 AC1).
func ApproveViaToolCode(t testing.TB, codes *confirm.Codes, op domain.Operation) confirm.Approval {
	t.Helper()
	if codes == nil {
		t.Fatal("testkit.ApproveViaToolCode: codes must not be nil")
	}
	ctx := context.Background()
	meta := confirm.OpMeta{
		ID:        op.ID,
		Digest:    op.PayloadDigest,
		Principal: op.PrincipalID,
		Preview:   op.PreviewText,
		ExpiresAt: op.ExpiresAt,
	}
	code, err := codes.Issue(ctx, meta)
	if err != nil {
		t.Fatalf("testkit.ApproveViaToolCode: Issue(%s) = %v", op.ID, err)
	}
	approval, err := codes.Verify(ctx, meta, code)
	if err != nil {
		t.Fatalf("testkit.ApproveViaToolCode: Verify(%s) = %v", op.ID, err)
	}
	if !approval.Valid() {
		t.Fatalf("testkit.ApproveViaToolCode: Verify(%s) returned invalid Approval", op.ID)
	}
	return approval
}
