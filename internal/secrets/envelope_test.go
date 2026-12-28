package secrets_test

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
)

func testKey(fill byte) []byte {
	k := make([]byte, secrets.KEKSize)
	for i := range k {
		k[i] = fill
	}
	return k
}

// T-03-01-1
// FR-010 AC1
func TestEnvelope_SealOpenRoundTrip(t *testing.T) {
	ctx := context.Background()
	key := testKey(0x01)
	env := secrets.NewEnvelope(secrets.StaticKEK("k1", key))
	aad := []byte("acc_1\x00long_lived")
	plain := []byte("super-secret-meta-token")

	ct, err := env.Seal(ctx, plain, aad)
	if err != nil {
		t.Fatalf("Seal() = %v", err)
	}
	if len(ct) == 0 {
		t.Fatal("Seal() returned empty ciphertext")
	}
	if ct[0] != 0x01 {
		t.Errorf("version byte = 0x%02x, want 0x01", ct[0])
	}
	if bytes.Contains(ct, plain) {
		t.Error("ciphertext contains plaintext")
	}
	gotID, err := secrets.ExtractKEKID(ct)
	if err != nil {
		t.Fatalf("ExtractKEKID() = %v", err)
	}
	if gotID != "k1" {
		t.Errorf("ExtractKEKID() = %q, want %q", gotID, "k1")
	}

	got, err := env.Open(ctx, ct, aad)
	if err != nil {
		t.Fatalf("Open() = %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Errorf("Open() = %q, want %q", got, plain)
	}

	t.Run("rewrap-preserves-plaintext-and-rotates-kek", func(t *testing.T) {
		keyB := testKey(0x02)
		rewrapped, err := secrets.Rewrap(ct, aad, key, "k2", keyB)
		if err != nil {
			t.Fatalf("Rewrap() = %v", err)
		}
		idB, err := secrets.ExtractKEKID(rewrapped)
		if err != nil {
			t.Fatalf("ExtractKEKID(rewrapped) = %v", err)
		}
		if idB != "k2" {
			t.Errorf("ExtractKEKID(rewrapped) = %q, want %q", idB, "k2")
		}
		openedB, err := secrets.OpenWithKey(rewrapped, aad, keyB)
		if err != nil {
			t.Fatalf("OpenWithKey(rewrapped, keyB) = %v", err)
		}
		if !bytes.Equal(openedB, plain) {
			t.Errorf("OpenWithKey(rewrapped, keyB) = %q, want %q", openedB, plain)
		}
		if gotA, err := secrets.OpenWithKey(rewrapped, aad, key); !errors.Is(err, secrets.ErrDecrypt) || gotA != nil {
			t.Errorf("OpenWithKey(rewrapped, oldKey) = (%v, %v), want (nil, ErrDecrypt)", gotA, err)
		}
		// Tampering the data ciphertext must cause Rewrap to fail with ErrDecrypt.
		corrupt := append([]byte(nil), ct...)
		corrupt[len(corrupt)-1] ^= 0xff
		if _, err := secrets.Rewrap(corrupt, aad, key, "k2", keyB); !errors.Is(err, secrets.ErrDecrypt) {
			t.Errorf("Rewrap(corrupt) err = %v, want ErrDecrypt", err)
		}
	})
}

// T-03-01-2
// FR-010 AC1
func TestEnvelope_FreshDEKPerSeal(t *testing.T) {
	ctx := context.Background()
	env := secrets.NewEnvelope(secrets.StaticKEK("k1", testKey(0x01)))
	aad := []byte("acc_1\x00long_lived")
	plain := []byte("same-plaintext-twice")

	ct1, err := env.Seal(ctx, plain, aad)
	if err != nil {
		t.Fatalf("first Seal() = %v", err)
	}
	ct2, err := env.Seal(ctx, plain, aad)
	if err != nil {
		t.Fatalf("second Seal() = %v", err)
	}
	if bytes.Equal(ct1, ct2) {
		t.Fatal("sealing the same plaintext twice produced identical ciphertexts")
	}

	// Layout: [0]=ver, [1]=len("k1")=2, [2..4]="k1", [4..16]=wrapNonce, [16..64]=wrappedDEK.
	wrappedDEK1 := ct1[16:64]
	wrappedDEK2 := ct2[16:64]
	if bytes.Equal(wrappedDEK1, wrappedDEK2) {
		t.Fatal("sealing twice produced identical wrapped DEKs")
	}

	got1, err := env.Open(ctx, ct1, aad)
	if err != nil || !bytes.Equal(got1, plain) {
		t.Fatalf("Open(ct1) = (%q, %v), want (%q, nil)", got1, err, plain)
	}
	got2, err := env.Open(ctx, ct2, aad)
	if err != nil || !bytes.Equal(got2, plain) {
		t.Fatalf("Open(ct2) = (%q, %v), want (%q, nil)", got2, err, plain)
	}
}

// T-03-01-3
// FR-010 AC1
func TestEnvelope_WrongAADFails(t *testing.T) {
	ctx := context.Background()
	env := secrets.NewEnvelope(secrets.StaticKEK("k1", testKey(0x01)))
	aad := []byte("acc_1\x00long_lived")
	plain := []byte("secret-value")

	ct, err := env.Seal(ctx, plain, aad)
	if err != nil {
		t.Fatalf("Seal() = %v", err)
	}

	cases := []struct {
		name string
		aad  []byte
	}{
		{name: "other-account", aad: []byte("acc_2\x00long_lived")},
		{name: "other-kind", aad: []byte("acc_1\x00short_lived")},
		{name: "empty-aad", aad: []byte{}},
		{name: "nil-aad", aad: nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := env.Open(ctx, ct, tc.aad)
			if !errors.Is(err, secrets.ErrDecrypt) {
				t.Errorf("Open(wrong aad %q) err = %v, want ErrDecrypt", tc.name, err)
			}
			if got != nil {
				t.Errorf("Open(wrong aad %q) plain = %v, want nil", tc.name, got)
			}
		})
	}
}

// T-03-01-4
// FR-010 AC3
func TestEnvelope_WrongKEK_ErrDecrypt(t *testing.T) {
	ctx := context.Background()
	envA := secrets.NewEnvelope(secrets.StaticKEK("kA", testKey(0x0a)))
	envB := secrets.NewEnvelope(secrets.StaticKEK("kB", testKey(0x0b)))
	aad := []byte("acc_1\x00long_lived")

	ct, err := envA.Seal(ctx, []byte("secret-under-A"), aad)
	if err != nil {
		t.Fatalf("Seal() = %v", err)
	}

	got, err := envB.Open(ctx, ct, aad)
	if !errors.Is(err, secrets.ErrDecrypt) {
		t.Errorf("Open(wrong KEK) err = %v, want ErrDecrypt", err)
	}
	if got != nil {
		t.Errorf("Open(wrong KEK) plain = %v, want nil", got)
	}

	t.Run("tampered-ciphertext", func(t *testing.T) {
		tampered := append([]byte(nil), ct...)
		tampered[len(tampered)-1] ^= 0x01
		got, err := envA.Open(ctx, tampered, aad)
		if !errors.Is(err, secrets.ErrDecrypt) || got != nil {
			t.Errorf("Open(tampered) = (%v, %v), want (nil, ErrDecrypt)", got, err)
		}
	})

	t.Run("missing-kek-returns-kek-unavailable", func(t *testing.T) {
		envNone := secrets.NewEnvelope(secrets.KEKChain())
		got, err := envNone.Open(ctx, ct, aad)
		if got != nil {
			t.Errorf("Open(no KEK) plain = %v, want nil", got)
		}
		de, ok := errs.As(err)
		if !ok || de.Code != errs.CodeKEKUnavailable {
			t.Errorf("Open(no KEK) err = %v, want errs.CodeKEKUnavailable", err)
		}
	})
}
