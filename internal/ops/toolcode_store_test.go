package ops_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func newToolCodeEnv(t *testing.T) (*testkit.DB, *testkit.Clock, *confirm.Codes, *testkit.RecordingNotifier, *ops.Service) {
	t.Helper()
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	kek := secrets.StaticKEK("test-kek", []byte("0123456789abcdef0123456789abcdef"))
	vault := secrets.NewVault(db.DB, secrets.NewEnvelope(kek), clk)
	pepper, err := confirm.LoadOrCreateCodePepper(ctx, vault)
	if err != nil {
		t.Fatalf("LoadOrCreateCodePepper: %v", err)
	}
	codes := confirm.NewCodes(db.DB, clk, pepper, obs.NewSecretRegistry())
	notifier := &testkit.RecordingNotifier{}
	svc := ops.New(
		db.DB, clk, testkit.SeqIDGen(), &releaseRecorder{},
		ops.WithCodes(codes),
		ops.WithNotifier(notifier),
	)
	return db, clk, codes, notifier, svc
}

func approvalCodeRowCount(t *testing.T, db *testkit.DB, opID string) int {
	t.Helper()
	var n int
	if err := db.SQL().QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM approval_codes WHERE op_id = ?`, opID,
	).Scan(&n); err != nil {
		t.Fatalf("count approval_codes: %v", err)
	}
	return n
}

func extractHumanCode(t *testing.T, notifier *testkit.RecordingNotifier, opID string) string {
	t.Helper()
	for _, n := range notifier.Notifications() {
		if n.Kind == ops.NotificationKindHumanCode && n.OpID == opID {
			return n.Message
		}
	}
	t.Fatalf("no human_code notification recorded for %s", opID)
	return ""
}

// T-05-07-1
// FR-037 AC1
func TestToolCode_IssueFormatAndOptIn(t *testing.T) {
	ctx := context.Background()
	db, _, _, notifier, svc := newToolCodeEnv(t)

	op, err := svc.Prepare(ctx, ops.PrepareInput{
		Principal: "p1",
		AccountID: "acct_1",
		Intent:    domain.PostIntent{Text: "Post via tool_code"},
		Preview:   "Post via tool_code",
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	// Remote mode or tool_code=false must return confirmation_denied and write no approval_codes row.
	deniedCases := []struct {
		name    string
		mode    confirm.Mode
		enabled bool
	}{
		{"remote_enabled", confirm.ModeRemote, true},
		{"local_disabled", confirm.ModeLocal, false},
		{"daemon_enabled", confirm.ModeLocalDaemon, true},
	}
	for _, tc := range deniedCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.RequestCode(ctx, "p1", op.ID, tc.mode, tc.enabled)
			e, ok := errs.As(err)
			if !ok || e.Code != errs.CodeConfirmationDenied {
				t.Fatalf("RequestCode(%s) = %v, want confirmation_denied", tc.name, err)
			}
			_, err = svc.ConfirmWithCode(ctx, "p1", op.ID, "AAAAAA", tc.mode, tc.enabled)
			e, ok = errs.As(err)
			if !ok || e.Code != errs.CodeConfirmationDenied {
				t.Fatalf("ConfirmWithCode(%s) = %v, want confirmation_denied", tc.name, err)
			}
			if n := approvalCodeRowCount(t, db, op.ID); n != 0 {
				t.Errorf("approval_codes has %d rows after denied RequestCode, want 0", n)
			}
		})
	}

	// Local mode with tool_code=true issues a 6-char RFC 4648 base32 code.
	res, err := svc.RequestCode(ctx, "p1", op.ID, confirm.ModeLocal, true)
	if err != nil {
		t.Fatalf("RequestCode(local, true) = %v", err)
	}
	if res.OpID != op.ID || res.Phase != domain.PREPARED || res.Channel != string(confirm.ChannelToolCode) {
		t.Errorf("RequestCode result = %+v", res)
	}

	code := extractHumanCode(t, notifier, op.ID)
	base32Re := regexp.MustCompile(`^[A-Z2-7]{6}$`)
	if !base32Re.MatchString(code) {
		t.Errorf("issued code %q does not match ^[A-Z2-7]{6}$", code)
	}
	if n := approvalCodeRowCount(t, db, op.ID); n != 1 {
		t.Errorf("approval_codes row count = %d, want 1", n)
	}
}

// T-05-07-2
// FR-037 AC2
func TestToolCode_HashOnlyAndNeverInResult(t *testing.T) {
	ctx := context.Background()
	db, _, _, notifier, svc := newToolCodeEnv(t)

	op, err := svc.Prepare(ctx, ops.PrepareInput{
		Principal: "p1",
		AccountID: "acct_1",
		Intent:    domain.PostIntent{Text: "Secret code check"},
		Preview:   "Secret code check",
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	reqRes, err := svc.RequestCode(ctx, "p1", op.ID, confirm.ModeLocal, true)
	if err != nil {
		t.Fatalf("RequestCode: %v", err)
	}
	code := extractHumanCode(t, notifier, op.ID)

	// 1. approval_codes.code_hash is neither plaintext nor unpeppered sha256(code).
	var storedHash string
	if err := db.SQL().QueryRowContext(ctx,
		`SELECT code_hash FROM approval_codes WHERE op_id = ?`, op.ID,
	).Scan(&storedHash); err != nil {
		t.Fatalf("select code_hash: %v", err)
	}
	unpeppered := sha256.Sum256([]byte(code))
	if storedHash == code || storedHash == hex.EncodeToString(unpeppered[:]) {
		t.Fatalf("code_hash %q must be peppered, not plaintext or bare sha256(code)", storedHash)
	}

	// 2. Raw persisted storage bytes must not contain code.
	rawDB := testkit.RawStorageBytes(t, db)
	if bytes.Contains(rawDB, []byte(code)) {
		t.Fatalf("raw storage contains plaintext confirmation code %q", code)
	}

	// 3. JSON of RequestCode result must not contain the code.
	reqJSON, err := json.Marshal(reqRes)
	if err != nil {
		t.Fatalf("marshal RequestCodeResult: %v", err)
	}
	if strings.Contains(string(reqJSON), code) {
		t.Fatalf("RequestCode JSON leaked confirmation code %q: %s", code, reqJSON)
	}

	// 4. JSON of ConfirmWithCode result must not contain the code.
	approved, err := svc.ConfirmWithCode(ctx, "p1", op.ID, code, confirm.ModeLocal, true)
	if err != nil {
		t.Fatalf("ConfirmWithCode: %v", err)
	}
	appJSON, err := json.Marshal(approved)
	if err != nil {
		t.Fatalf("marshal approved op: %v", err)
	}
	if strings.Contains(string(appJSON), code) {
		t.Fatalf("ConfirmWithCode result JSON leaked confirmation code %q: %s", code, appJSON)
	}
}

// T-05-07-5
// FR-037 AC2
func TestToolCode_SingleUseAndApproves(t *testing.T) {
	ctx := context.Background()
	db, _, codes, notifier, svc := newToolCodeEnv(t)

	op, err := svc.Prepare(ctx, ops.PrepareInput{
		Principal: "p1",
		AccountID: "acct_1",
		Intent:    domain.PostIntent{Text: "Single use post"},
		Preview:   "Single use post",
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	if _, err := svc.RequestCode(ctx, "p1", op.ID, confirm.ModeLocal, true); err != nil {
		t.Fatalf("RequestCode: %v", err)
	}
	code := extractHumanCode(t, notifier, op.ID)

	approved, err := svc.ConfirmWithCode(ctx, "p1", op.ID, code, confirm.ModeLocal, true)
	if err != nil {
		t.Fatalf("ConfirmWithCode: %v", err)
	}
	if approved.Phase != domain.APPROVED {
		t.Errorf("Phase = %q, want APPROVED", approved.Phase)
	}
	if approved.ConfirmChannel != string(confirm.ChannelToolCode) {
		t.Errorf("ConfirmChannel = %q, want tool_code", approved.ConfirmChannel)
	}
	if n := approvalCodeRowCount(t, db, op.ID); n != 0 {
		t.Errorf("approval_codes row still exists after successful verification (%d)", n)
	}

	// Reusing the same code fails with confirmation_code_invalid.
	_, err = svc.ConfirmWithCode(ctx, "p1", op.ID, code, confirm.ModeLocal, true)
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeConfirmationCodeInvalid {
		t.Fatalf("second ConfirmWithCode = %v, want confirmation_code_invalid", err)
	}

	// Also exercise testkit.ApproveViaToolCode end-to-end through the real tool_code channel.
	op2, err := svc.Prepare(ctx, ops.PrepareInput{
		Principal: "p1",
		AccountID: "acct_1",
		Intent:    domain.PostIntent{Text: "Via testkit helper"},
		Preview:   "Via testkit helper",
	})
	if err != nil {
		t.Fatalf("Prepare op2: %v", err)
	}
	approval := testkit.ApproveViaToolCode(t, codes, op2)
	approved2, err := svc.Approve(ctx, approval)
	if err != nil {
		t.Fatalf("Approve via testkit.ApproveViaToolCode: %v", err)
	}
	if approved2.Phase != domain.APPROVED || approved2.ConfirmChannel != string(confirm.ChannelToolCode) {
		t.Errorf("approved2 = phase:%q channel:%q, want APPROVED/tool_code", approved2.Phase, approved2.ConfirmChannel)
	}
}

// T-05-07-6
// FR-036 AC1
func TestOperationConfirm_DestructiveDenied(t *testing.T) {
	ctx := context.Background()
	db, _, _, _, svc := newToolCodeEnv(t)

	op, err := svc.Prepare(ctx, ops.PrepareInput{
		Principal: "p1",
		AccountID: "acct_1",
		Intent:    domain.DisconnectIntent{Account: "@alice", AccountID: "acct_1"},
		Preview:   "Disconnect @alice and delete its stored tokens from this server.",
	})
	if err != nil {
		t.Fatalf("Prepare DisconnectIntent: %v", err)
	}

	_, err = svc.RequestCode(ctx, "p1", op.ID, confirm.ModeLocal, true)
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeConfirmationDenied {
		t.Fatalf("RequestCode(destructive) = %v, want confirmation_denied", err)
	}
	if e.Details["reason"] != "destructive_requires_human" {
		t.Errorf("details.reason = %#v, want destructive_requires_human", e.Details["reason"])
	}
	if n := approvalCodeRowCount(t, db, op.ID); n != 0 {
		t.Errorf("approval_codes row count = %d, want 0", n)
	}

	_, err = svc.ConfirmWithCode(ctx, "p1", op.ID, "AAAAAA", confirm.ModeLocal, true)
	e, ok = errs.As(err)
	if !ok || e.Code != errs.CodeConfirmationDenied {
		t.Fatalf("ConfirmWithCode(destructive) = %v, want confirmation_denied", err)
	}
	if e.Details["reason"] != "destructive_requires_human" {
		t.Errorf("details.reason = %#v, want destructive_requires_human", e.Details["reason"])
	}
	if n := approvalCodeRowCount(t, db, op.ID); n != 0 {
		t.Errorf("approval_codes row count after ConfirmWithCode = %d, want 0", n)
	}
}
