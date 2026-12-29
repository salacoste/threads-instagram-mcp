package installer_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/installer"
)

func fixedNow() time.Time {
	return time.Date(2026, 4, 15, 10, 20, 30, 0, time.UTC)
}

func TestDefaultConfigPathFor_AllClientsAndOS(t *testing.T) {
	home := "/home/tester"
	appData := `C:\Users\tester\AppData\Roaming`

	cases := []struct {
		client string
		goos   string
		want   string
	}{
		{installer.ClientClaudeDesktop, "darwin", filepath.Join(home, "Library", "Application Support", "Claude", "claude_desktop_config.json")},
		{installer.ClientClaudeDesktop, "linux", filepath.Join(home, ".config", "Claude", "claude_desktop_config.json")},
		{installer.ClientClaudeDesktop, "windows", filepath.Join(appData, "Claude", "claude_desktop_config.json")},
		{installer.ClientClaudeCode, "darwin", filepath.Join(home, ".claude.json")},
		{installer.ClientClaudeCode, "linux", filepath.Join(home, ".claude.json")},
		{installer.ClientCursor, "darwin", filepath.Join(home, ".cursor", "mcp.json")},
		{installer.ClientCursor, "linux", filepath.Join(home, ".cursor", "mcp.json")},
		{installer.ClientVSCode, "darwin", filepath.Join(home, "Library", "Application Support", "Code", "User", "mcp.json")},
		{installer.ClientVSCode, "linux", filepath.Join(home, ".config", "Code", "User", "mcp.json")},
		{installer.ClientVSCode, "windows", filepath.Join(appData, "Code", "User", "mcp.json")},
		{installer.ClientCodex, "darwin", filepath.Join(home, ".codex", "config.toml")},
		{installer.ClientCodex, "linux", filepath.Join(home, ".codex", "config.toml")},
	}

	for _, tc := range cases {
		got, err := installer.DefaultConfigPathFor(tc.client, tc.goos, home, appData)
		if err != nil {
			t.Fatalf("DefaultConfigPathFor(%q, %q): %v", tc.client, tc.goos, err)
		}
		if got != tc.want {
			t.Errorf("DefaultConfigPathFor(%q, %q) = %q, want %q", tc.client, tc.goos, got, tc.want)
		}
	}

	if _, err := installer.DefaultConfigPathFor("unknown-client", "linux", home, appData); !errors.Is(err, installer.ErrUnsupportedClient) {
		t.Fatalf("expected ErrUnsupportedClient, got %v", err)
	}
}

func TestInstall_AllFiveClientsFreshAndIdempotent(t *testing.T) {
	for _, client := range installer.SupportedClients() {
		t.Run(client, func(t *testing.T) {
			dir := t.TempDir()
			ext := ".json"
			if client == installer.ClientCodex {
				ext = ".toml"
			}
			cfgPath := filepath.Join(dir, "nested", client+ext)

			opts := installer.Options{
				Client:     client,
				ConfigPath: cfgPath,
				Tools:      "threads_post,threads_me",
				Toolsets:   "threads.read,threads.write",
				ReadOnly:   true,
				EnableIGDM: true,
				Now:        fixedNow,
			}

			res, err := installer.Install(opts)
			if err != nil {
				t.Fatalf("Install(%s) failed: %v", client, err)
			}
			if !res.Changed {
				t.Fatalf("expected Changed=true on fresh install")
			}
			if res.BackupPath != "" {
				t.Fatalf("expected no backup on fresh install, got %q", res.BackupPath)
			}
			if res.Diff == "" {
				t.Fatalf("expected non-empty diff on fresh install")
			}

			raw, err := os.ReadFile(cfgPath)
			if err != nil {
				t.Fatalf("read written config: %v", err)
			}
			if !strings.HasSuffix(string(raw), "\n") {
				t.Fatalf("config must end with trailing newline")
			}

			if client == installer.ClientCodex {
				s := string(raw)
				if !strings.Contains(s, "[mcp_servers.threads-instagram-mcp]") {
					t.Fatalf("missing codex section:\n%s", s)
				}
				if !strings.Contains(s, `command = "threads-instagram-mcp"`) {
					t.Fatalf("missing command:\n%s", s)
				}
				if !strings.Contains(s, `"--tools=threads_post,threads_me"`) || !strings.Contains(s, `"--readonly"`) || !strings.Contains(s, `"--enable-ig-dm"`) {
					t.Fatalf("missing expected args:\n%s", s)
				}
			} else {
				var doc map[string]any
				if err := json.Unmarshal(raw, &doc); err != nil {
					t.Fatalf("written JSON invalid: %v\n%s", err, raw)
				}
				key := "mcpServers"
				if client == installer.ClientVSCode {
					key = "servers"
				}
				servers, ok := doc[key].(map[string]any)
				if !ok {
					t.Fatalf("missing %q object in %v", key, doc)
				}
				entry, ok := servers[installer.ServerName].(map[string]any)
				if !ok {
					t.Fatalf("missing %q entry in %v", installer.ServerName, servers)
				}
				if entry["command"] != "threads-instagram-mcp" {
					t.Fatalf("command = %v, want threads-instagram-mcp", entry["command"])
				}
				if client == installer.ClientVSCode && entry["type"] != "stdio" {
					t.Fatalf("vscode entry missing type=stdio: %v", entry)
				}
				if client != installer.ClientVSCode {
					if _, hasType := entry["type"]; hasType {
						t.Fatalf("non-vscode client %s should not set type: %v", client, entry)
					}
				}
			}

			// Idempotent re-install: no changes, no backup created.
			res2, err := installer.Install(opts)
			if err != nil {
				t.Fatalf("second Install(%s) failed: %v", client, err)
			}
			if res2.Changed {
				t.Fatalf("expected Changed=false on idempotent re-install, diff:\n%s", res2.Diff)
			}
			if res2.BackupPath != "" {
				t.Fatalf("expected no backup on idempotent re-install, got %q", res2.BackupPath)
			}
			if res2.Diff != "" {
				t.Fatalf("expected empty diff on idempotent re-install, got:\n%s", res2.Diff)
			}
		})
	}
}

func TestInstall_DryRunZeroDiskWrites(t *testing.T) {
	dir := t.TempDir()
	nestedDir := filepath.Join(dir, "does-not-exist")
	cfgPath := filepath.Join(nestedDir, "mcp.json")

	res, err := installer.Install(installer.Options{
		Client:     installer.ClientCursor,
		ConfigPath: cfgPath,
		DryRun:     true,
		Now:        fixedNow,
	})
	if err != nil {
		t.Fatalf("dry-run Install failed: %v", err)
	}
	if !res.DryRun || !res.Changed || res.Diff == "" {
		t.Fatalf("unexpected dry-run result: %+v", res)
	}
	if _, err := os.Stat(nestedDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry-run must NOT create parent directory, stat err=%v", err)
	}
	if _, err := os.Stat(cfgPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry-run must NOT create config file, stat err=%v", err)
	}
}

func TestInstall_JSONPreservesSiblingsAndCreatesBackup(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "claude_desktop_config.json")
	original := `{
  "theme": "dark",
  "mcpServers": {
    "other-server": {
      "command": "node",
      "args": ["other.js"]
    }
  }
}
`
	if err := os.WriteFile(cfgPath, []byte(original), 0o600); err != nil {
		t.Fatalf("write seed config: %v", err)
	}

	res, err := installer.Install(installer.Options{
		Client:     installer.ClientClaudeDesktop,
		ConfigPath: cfgPath,
		BinaryPath: "/usr/local/bin/threads-instagram-mcp",
		ReadOnly:   true,
		Now:        fixedNow,
	})
	if err != nil {
		t.Fatalf("Install failed: %v", err)
	}
	if !res.Changed {
		t.Fatalf("expected Changed=true")
	}
	wantBak := cfgPath + ".20260415T102030Z.bak"
	if res.BackupPath != wantBak {
		t.Fatalf("BackupPath = %q, want %q", res.BackupPath, wantBak)
	}
	bakBytes, err := os.ReadFile(wantBak)
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	if string(bakBytes) != original {
		t.Fatalf("backup content mismatch:\ngot:\n%s\nwant:\n%s", bakBytes, original)
	}

	updatedBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read updated config: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(updatedBytes, &doc); err != nil {
		t.Fatalf("unmarshal updated: %v", err)
	}
	if doc["theme"] != "dark" {
		t.Fatalf("top-level key 'theme' not preserved: %v", doc["theme"])
	}
	servers := doc["mcpServers"].(map[string]any)
	if _, ok := servers["other-server"]; !ok {
		t.Fatalf("sibling server 'other-server' not preserved: %v", servers)
	}
	ours := servers[installer.ServerName].(map[string]any)
	if ours["command"] != "/usr/local/bin/threads-instagram-mcp" {
		t.Fatalf("command = %v", ours["command"])
	}
}

func TestInstall_CodexTOMLPreservesSiblingsAndReplacesExisting(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	original := `model = "gpt-5"

[mcp_servers.other-tool]
command = "other-bin"
args = ["--flag"]

[mcp_servers.threads-instagram-mcp]
command = "npx"
args = ["-y", "threads-instagram-mcp", "serve", "--mode=local"]

[mcp_servers.third-tool]
command = "third-bin"
args = []
`
	if err := os.WriteFile(cfgPath, []byte(original), 0o600); err != nil {
		t.Fatalf("write seed toml: %v", err)
	}

	res, err := installer.Install(installer.Options{
		Client:     installer.ClientCodex,
		ConfigPath: cfgPath,
		ReadOnly:   true,
		Now:        fixedNow,
	})
	if err != nil {
		t.Fatalf("Install codex failed: %v", err)
	}
	if !res.Changed || res.BackupPath == "" {
		t.Fatalf("expected change + backup, got %+v", res)
	}

	updated, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read updated toml: %v", err)
	}
	s := string(updated)
	for _, mustKeep := range []string{
		`model = "gpt-5"`,
		`[mcp_servers.other-tool]`,
		`command = "other-bin"`,
		`[mcp_servers.third-tool]`,
		`command = "third-bin"`,
		`[mcp_servers.threads-instagram-mcp]`,
		`command = "threads-instagram-mcp"`,
		`args = ["serve", "--mode=local", "--readonly"]`,
	} {
		if !strings.Contains(s, mustKeep) {
			t.Errorf("updated codex.toml missing %q:\n%s", mustKeep, s)
		}
	}
	if strings.Contains(s, `command = "npx"`) {
		t.Errorf("old npx command should have been replaced:\n%s", s)
	}
}

func TestInstall_RefusesCorruptJSONAndTOML(t *testing.T) {
	t.Run("corrupt json syntax", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "mcp.json")
		corrupt := `{"mcpServers": { broken json`
		if err := os.WriteFile(cfgPath, []byte(corrupt), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
		_, err := installer.Install(installer.Options{
			Client:     installer.ClientCursor,
			ConfigPath: cfgPath,
			Now:        fixedNow,
		})
		if !errors.Is(err, installer.ErrInvalidConfig) {
			t.Fatalf("expected ErrInvalidConfig, got %v", err)
		}
		got, _ := os.ReadFile(cfgPath)
		if string(got) != corrupt {
			t.Fatalf("corrupt file must not be overwritten")
		}
	})

	t.Run("json non-object mcpServers", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "mcp.json")
		corrupt := `{"mcpServers": ["not-an-object"]}`
		if err := os.WriteFile(cfgPath, []byte(corrupt), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
		_, err := installer.Install(installer.Options{
			Client:     installer.ClientClaudeCode,
			ConfigPath: cfgPath,
			Now:        fixedNow,
		})
		if !errors.Is(err, installer.ErrInvalidConfig) {
			t.Fatalf("expected ErrInvalidConfig, got %v", err)
		}
	})

	t.Run("corrupt toml", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.toml")
		corrupt := "[mcp_servers.broken\ncommand = \"unterminated\n"
		if err := os.WriteFile(cfgPath, []byte(corrupt), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
		_, err := installer.Install(installer.Options{
			Client:     installer.ClientCodex,
			ConfigPath: cfgPath,
			Now:        fixedNow,
		})
		if !errors.Is(err, installer.ErrInvalidConfig) {
			t.Fatalf("expected ErrInvalidConfig, got %v", err)
		}
		got, _ := os.ReadFile(cfgPath)
		if string(got) != corrupt {
			t.Fatalf("corrupt toml must not be overwritten")
		}
	})
}
