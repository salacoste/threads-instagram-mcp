package confirm_test

import (
	"encoding/base64"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func requireMismatch(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("Open() = nil error, want confirmation_mismatch")
	}
	e, ok := errs.As(err)
	if !ok {
		t.Fatalf("Open() error = %T (%v), want *errs.Error", err, err)
	}
	if e.Code != errs.CodeConfirmationMismatch {
		t.Errorf("Open() error code = %q, want %q", e.Code, errs.CodeConfirmationMismatch)
	}
}

// T-05-05-1
// FR-035 AC2
func TestRequestState_RoundTrip(t *testing.T) {
	codec := confirm.NewStateCodec(testStateKey())
	exp := testkit.T0.Add(15 * time.Minute)
	digest := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	state := codec.Seal("op_0001", digest, "p1", exp)
	if state == "" {
		t.Fatal("Seal() returned empty string")
	}

	claims, err := codec.Open(state, testkit.T0.Add(time.Minute))
	if err != nil {
		t.Fatalf("Open() = %v", err)
	}
	if claims.OpID != "op_0001" {
		t.Errorf("claims.OpID = %q, want op_0001", claims.OpID)
	}
	if claims.Digest != digest {
		t.Errorf("claims.Digest = %q, want %q", claims.Digest, digest)
	}
	if claims.Principal != "p1" {
		t.Errorf("claims.Principal = %q, want p1", claims.Principal)
	}
	if !claims.ExpiresAt.Equal(exp) {
		t.Errorf("claims.ExpiresAt = %v, want %v", claims.ExpiresAt, exp)
	}
}

// T-05-05-2
// FR-035 AC2
func TestRequestState_TamperedExpiredForeignKey(t *testing.T) {
	codec := confirm.NewStateCodec(testStateKey())
	exp := testkit.T0.Add(15 * time.Minute)
	now := testkit.T0.Add(time.Minute)
	valid := codec.Seal("op_0001", "digest_abc", "p1", exp)

	raw, err := base64.RawURLEncoding.DecodeString(valid)
	if err != nil {
		t.Fatalf("decode valid state: %v", err)
	}

	t.Run("flip_every_raw_byte", func(t *testing.T) {
		for i := range raw {
			mut := make([]byte, len(raw))
			copy(mut, raw)
			mut[i] ^= 0x01
			_, err := codec.Open(base64.RawURLEncoding.EncodeToString(mut), now)
			requireMismatch(t, err)
		}
	})

	t.Run("truncated_by_1_byte", func(t *testing.T) {
		_, err := codec.Open(valid[:len(valid)-1], now)
		requireMismatch(t, err)
	})

	t.Run("empty_string", func(t *testing.T) {
		_, err := codec.Open("", now)
		requireMismatch(t, err)
	})

	t.Run("not_base64", func(t *testing.T) {
		_, err := codec.Open("!!!not-valid-base64!!!", now)
		requireMismatch(t, err)
	})

	t.Run("wrong_version_byte", func(t *testing.T) {
		mut := make([]byte, len(raw))
		copy(mut, raw)
		mut[0] = 0x02
		_, err := codec.Open(base64.RawURLEncoding.EncodeToString(mut), now)
		requireMismatch(t, err)
	})

	t.Run("sealed_with_another_key", func(t *testing.T) {
		otherKey := []byte("fedcba9876543210fedcba9876543210")
		other := confirm.NewStateCodec(otherKey)
		foreign := other.Seal("op_0001", "digest_abc", "p1", exp)
		_, err := codec.Open(foreign, now)
		requireMismatch(t, err)
	})

	t.Run("opened_at_exp_plus_1s", func(t *testing.T) {
		_, err := codec.Open(valid, exp.Add(time.Second))
		requireMismatch(t, err)
	})

	t.Run("opened_at_exact_exp", func(t *testing.T) {
		_, err := codec.Open(valid, exp)
		requireMismatch(t, err)
	})
}
