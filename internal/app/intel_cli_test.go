package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/intel"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

func testKEKEnvValue() string {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	return base64.StdEncoding.EncodeToString(key)
}

func TestRunIntelCLI_RejectsRawTokenFlag_WithoutEcho(t *testing.T) {
	const secret = "EXAMPLE_RAW_TOKEN_VALUE_999"
	var stdout, stderr bytes.Buffer

	code := RunIntelCLI(
		context.Background(),
		[]string{"ad-library", "set-token", "--token=" + secret},
		map[string]string{},
		nil,
		&stdout,
		&stderr,
	)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if strings.Contains(stdout.String(), secret) || strings.Contains(stderr.String(), secret) {
		t.Fatalf("raw token leaked to output! stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "--token flag is forbidden") {
		t.Fatalf("unexpected stderr: %q", stderr.String())
	}
}

func TestRunIntelCLI_SetToken_StdinAndEnv_SealsVaultWithoutEcho(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "intel.db")
	kekVal := testKEKEnvValue()

	// 1. Seal via --token-stdin
	const tokStdin = "EXAMPLE_STDIN_TOKEN_VALUE_12345"
	var stdout, stderr bytes.Buffer
	env := map[string]string{
		secrets.EnvKEKVar: kekVal,
	}
	code := RunIntelCLI(
		ctx,
		[]string{"ad-library", "set-token", "--token-stdin", "--db-path=" + dbPath},
		env,
		strings.NewReader(tokStdin+"\n"),
		&stdout,
		&stderr,
	)
	if code != 0 {
		t.Fatalf("stdin exit code = %d, want 0; stderr=%q", code, stderr.String())
	}
	if strings.Contains(stdout.String(), tokStdin) || strings.Contains(stderr.String(), tokStdin) {
		t.Fatalf("token leaked to output! stdout=%q stderr=%q", stdout.String(), stderr.String())
	}

	// Verify sealed in vault.
	db, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	kekProv, err := resolveKEKProvider("", secrets.EnvKEKVar, env, false)
	if err != nil {
		t.Fatalf("resolveKEKProvider: %v", err)
	}
	vault := secrets.NewVault(db, secrets.NewEnvelope(kekProv), clock.Real{})
	got, err := vault.Get(ctx, intel.VaultKeyAdLibraryToken)
	if err != nil {
		t.Fatalf("vault.Get: %v", err)
	}
	if string(got) != tokStdin {
		t.Fatalf("vault value mismatch")
	}

	// 2. Overwrite via --token-env
	const tokEnv = "EXAMPLE_ENV_TOKEN_VALUE_67890"
	stdout.Reset()
	stderr.Reset()
	env["MY_ADLIB_TOK"] = tokEnv
	code = RunIntelCLI(
		ctx,
		[]string{"ad-library", "set-token", "--token-env=MY_ADLIB_TOK", "--db-path=" + dbPath},
		env,
		nil,
		&stdout,
		&stderr,
	)
	if code != 0 {
		t.Fatalf("env exit code = %d, want 0; stderr=%q", code, stderr.String())
	}
	if strings.Contains(stdout.String(), tokEnv) || strings.Contains(stderr.String(), tokEnv) {
		t.Fatalf("env token leaked to output! stdout=%q stderr=%q", stdout.String(), stderr.String())
	}

	got2, err := vault.Get(ctx, intel.VaultKeyAdLibraryToken)
	if err != nil {
		t.Fatalf("vault.Get after env: %v", err)
	}
	if string(got2) != tokEnv {
		t.Fatalf("vault value mismatch after env update")
	}

	// Ensure no stray files or plaintext token in db file.
	rawDB, err := os.ReadFile(dbPath)
	if err == nil {
		if bytes.Contains(rawDB, []byte(tokStdin)) || bytes.Contains(rawDB, []byte(tokEnv)) {
			t.Fatal("plaintext Ad Library token found on disk in SQLite file")
		}
	}
}
