package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/intel"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

func TestRunIntelBYOKCLI_RejectsRawKeyFlag_WithoutEcho(t *testing.T) {
	const secret = "EXAMPLE_BYOK_KEY_RAW_999"
	var stdout, stderr bytes.Buffer

	code := RunIntelBYOKCLI(
		context.Background(),
		[]string{"byok", "set-key", "--key=" + secret},
		map[string]string{},
		nil,
		&stdout,
		&stderr,
	)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if strings.Contains(stdout.String(), secret) || strings.Contains(stderr.String(), secret) {
		t.Fatalf("raw key leaked to output! stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "--key flag is forbidden") {
		t.Fatalf("unexpected stderr: %q", stderr.String())
	}
}

func TestRunIntelBYOKCLI_SetKey_StdinAndEnv_SealsPerPrincipalWithoutEcho(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "byok.db")
	kekVal := testKEKEnvValue()

	// 1. Seal default principal via --key-stdin.
	const keyStdin = "EXAMPLE_BYOK_KEY_STDIN_12345"
	var stdout, stderr bytes.Buffer
	env := map[string]string{
		secrets.EnvKEKVar: kekVal,
	}
	code := RunIntelBYOKCLI(
		ctx,
		[]string{"byok", "set-key", "--key-stdin", "--db-path=" + dbPath},
		env,
		strings.NewReader(keyStdin+"\n"),
		&stdout,
		&stderr,
	)
	if code != 0 {
		t.Fatalf("stdin exit code = %d, want 0; stderr=%q", code, stderr.String())
	}
	if strings.Contains(stdout.String(), keyStdin) || strings.Contains(stderr.String(), keyStdin) {
		t.Fatalf("key leaked to output! stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), `"vault:intel.byok.default"`) {
		t.Fatalf("unexpected stdout: %q", stdout.String())
	}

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
	got, err := vault.Get(ctx, intel.BYOKVaultKey("default"))
	if err != nil {
		t.Fatalf("vault.Get(default): %v", err)
	}
	if string(got) != keyStdin {
		t.Fatalf("vault value mismatch for default principal")
	}

	// 2. Seal custom principal via --key-env.
	const keyEnv = "EXAMPLE_BYOK_KEY_ENV_67890"
	stdout.Reset()
	stderr.Reset()
	env["MY_BYOK_API_KEY"] = keyEnv
	code = RunIntelBYOKCLI(
		ctx,
		[]string{"byok", "set-key", "--key-env=MY_BYOK_API_KEY", "--principal=agency-a", "--db-path=" + dbPath},
		env,
		nil,
		&stdout,
		&stderr,
	)
	if code != 0 {
		t.Fatalf("env exit code = %d, want 0; stderr=%q", code, stderr.String())
	}
	if strings.Contains(stdout.String(), keyEnv) || strings.Contains(stderr.String(), keyEnv) {
		t.Fatalf("env key leaked to output! stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), `"vault:intel.byok.agency-a"`) {
		t.Fatalf("unexpected stdout: %q", stdout.String())
	}

	gotAgency, err := vault.Get(ctx, intel.BYOKVaultKey("agency-a"))
	if err != nil {
		t.Fatalf("vault.Get(agency-a): %v", err)
	}
	if string(gotAgency) != keyEnv {
		t.Fatalf("vault value mismatch for agency-a principal")
	}

	// Ensure no plaintext key appears in the SQLite file on disk.
	rawDB, err := os.ReadFile(dbPath)
	if err == nil {
		if bytes.Contains(rawDB, []byte(keyStdin)) || bytes.Contains(rawDB, []byte(keyEnv)) {
			t.Fatal("plaintext BYOK key found on disk in SQLite file")
		}
	}
}
