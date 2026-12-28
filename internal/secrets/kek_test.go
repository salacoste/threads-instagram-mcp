package secrets_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
)

func writeKEKFile(t *testing.T, dir, name string, key []byte, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(dir, name)
	encoded := base64.StdEncoding.EncodeToString(key) + "\n"
	if err := os.WriteFile(p, []byte(encoded), 0o600); err != nil {
		t.Fatalf("WriteFile(%s) = %v", p, err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatalf("Chmod(%s, %o) = %v", p, mode, err)
	}
	return p
}

// T-03-01-5
// FR-010 AC2
func TestKEKChain_Order(t *testing.T) {
	ctx := context.Background()
	keyRing := testKey(0x11)
	keyEnv := testKey(0x22)
	keyFile := testKey(0x33)

	t.Run("keyring+env+file->keyring", func(t *testing.T) {
		keyring.MockInit()
		if err := keyring.Set(secrets.KeyringService, secrets.KeyringUser, base64.StdEncoding.EncodeToString(keyRing)); err != nil {
			t.Fatalf("keyring.Set = %v", err)
		}
		t.Setenv(secrets.EnvKEKVar, base64.StdEncoding.EncodeToString(keyEnv))
		fp := writeKEKFile(t, t.TempDir(), "kek.key", keyFile, 0o600)

		chain := secrets.KEKChain(secrets.KeyringKEK(), secrets.EnvKEK(), secrets.FileKEK(fp))
		id, got, err := chain.KEK(ctx)
		if err != nil {
			t.Fatalf("KEK() = %v", err)
		}
		if !bytes.Equal(got, keyRing) {
			t.Errorf("got key %x, want keyring key %x", got, keyRing)
		}
		if id != secrets.KEKID(keyRing) {
			t.Errorf("id = %q, want %q", id, secrets.KEKID(keyRing))
		}
	})

	t.Run("env+file->env", func(t *testing.T) {
		keyring.MockInit()
		t.Setenv(secrets.EnvKEKVar, base64.StdEncoding.EncodeToString(keyEnv))
		fp := writeKEKFile(t, t.TempDir(), "kek.key", keyFile, 0o600)

		chain := secrets.KEKChain(secrets.KeyringKEK(), secrets.EnvKEK(), secrets.FileKEK(fp))
		id, got, err := chain.KEK(ctx)
		if err != nil {
			t.Fatalf("KEK() = %v", err)
		}
		if !bytes.Equal(got, keyEnv) {
			t.Errorf("got key %x, want env key %x", got, keyEnv)
		}
		if id != secrets.KEKID(keyEnv) {
			t.Errorf("id = %q, want %q", id, secrets.KEKID(keyEnv))
		}
	})

	t.Run("file->file", func(t *testing.T) {
		keyring.MockInit()
		t.Setenv(secrets.EnvKEKVar, "")
		fp := writeKEKFile(t, t.TempDir(), "kek.key", keyFile, 0o600)

		chain := secrets.KEKChain(secrets.KeyringKEK(), secrets.EnvKEK(), secrets.FileKEK(fp))
		id, got, err := chain.KEK(ctx)
		if err != nil {
			t.Fatalf("KEK() = %v", err)
		}
		if !bytes.Equal(got, keyFile) {
			t.Errorf("got key %x, want file key %x", got, keyFile)
		}
		if id != secrets.KEKID(keyFile) {
			t.Errorf("id = %q, want %q", id, secrets.KEKID(keyFile))
		}
	})

	t.Run("none->kek_unavailable", func(t *testing.T) {
		keyring.MockInit()
		t.Setenv(secrets.EnvKEKVar, "")
		missing := filepath.Join(t.TempDir(), "does-not-exist.key")

		chain := secrets.KEKChain(secrets.KeyringKEK(), secrets.EnvKEK(), secrets.FileKEK(missing))
		_, _, err := chain.KEK(ctx)
		if err == nil {
			t.Fatal("KEK() = nil, want kek_unavailable")
		}
		de, ok := errs.As(err)
		if !ok {
			t.Fatalf("err is not *errs.Error: %T (%v)", err, err)
		}
		if de.Code != errs.CodeKEKUnavailable {
			t.Errorf("Code = %q, want %q", de.Code, errs.CodeKEKUnavailable)
		}
		hint := strings.ToLower(de.Hint)
		for _, want := range []string{"keyring", strings.ToLower(secrets.EnvKEKVar), "file"} {
			if !strings.Contains(hint, want) {
				t.Errorf("Hint %q does not mention %q", de.Hint, want)
			}
		}
	})
}

// T-03-01-6
// FR-010 AC2
func TestFileKEK_RejectsModeWiderThan0600(t *testing.T) {
	ctx := context.Background()
	key := testKey(0x44)

	t.Run("0600-ok", func(t *testing.T) {
		fp := writeKEKFile(t, t.TempDir(), "ok.key", key, 0o600)
		id, got, err := secrets.FileKEK(fp).KEK(ctx)
		if err != nil {
			t.Fatalf("FileKEK(0600) = %v", err)
		}
		if !bytes.Equal(got, key) {
			t.Errorf("got key %x, want %x", got, key)
		}
		if id != secrets.KEKID(key) {
			t.Errorf("id = %q, want %q", id, secrets.KEKID(key))
		}
	})

	for _, mode := range []os.FileMode{0o644, 0o640, 0o604, 0o700} {
		t.Run(mode.String(), func(t *testing.T) {
			fp := writeKEKFile(t, t.TempDir(), "bad.key", key, mode)
			_, _, err := secrets.FileKEK(fp).KEK(ctx)
			if err == nil {
				t.Fatalf("FileKEK(%o) = nil, want kek_unavailable", mode)
			}
			de, ok := errs.As(err)
			if !ok {
				t.Fatalf("err is not *errs.Error: %T (%v)", err, err)
			}
			if de.Code != errs.CodeKEKUnavailable {
				t.Errorf("Code = %q, want %q", de.Code, errs.CodeKEKUnavailable)
			}
			if !strings.Contains(de.Hint, "chmod 600") {
				t.Errorf("Hint = %q, want it to contain %q", de.Hint, "chmod 600")
			}
		})
	}
}

// T-03-01-7
// FR-010 AC2
func TestEnvKEK_InvalidValue(t *testing.T) {
	ctx := context.Background()

	cases := []struct {
		name string
		val  string
	}{
		{name: "not-base64", val: "!!!not-valid-base64-MARKER_SECRET_VALUE!!!"},
		{name: "16-bytes", val: base64.StdEncoding.EncodeToString(make([]byte, 16))},
		{name: "64-bytes", val: base64.StdEncoding.EncodeToString(make([]byte, 64))},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(secrets.EnvKEKVar, tc.val)
			_, _, err := secrets.EnvKEK().KEK(ctx)
			if err == nil {
				t.Fatalf("EnvKEK(%s) = nil, want kek_unavailable", tc.name)
			}
			de, ok := errs.As(err)
			if !ok {
				t.Fatalf("err is not *errs.Error: %T (%v)", err, err)
			}
			if de.Code != errs.CodeKEKUnavailable {
				t.Errorf("Code = %q, want %q", de.Code, errs.CodeKEKUnavailable)
			}
			if strings.Contains(err.Error(), tc.val) {
				t.Errorf("error text leaked env value %q: %s", tc.val, err.Error())
			}
			if strings.Contains(de.Hint, tc.val) {
				t.Errorf("error hint leaked env value %q: %s", tc.val, de.Hint)
			}
		})
	}
}
