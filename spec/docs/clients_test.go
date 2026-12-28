package docs_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type clientServerSpec struct {
	Type    string   `json:"type"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

// T-15-05-1
// FR-102 AC1
func TestDocs_ClientConfigs_Parse(t *testing.T) {
	root := repoRoot(t)
	clientsDir := filepath.Join(root, "docs", "clients")

	expected := []string{
		"claude-desktop.json",
		"claude-code.json",
		"cursor.json",
		"vscode.json",
		"codex.toml",
		"chatgpt-remote.md",
	}
	for _, name := range expected {
		p := filepath.Join(clientsDir, name)
		info, err := os.Stat(p)
		if err != nil {
			t.Fatalf("expected client config %s: %v", p, err)
		}
		if info.IsDir() || info.Size() == 0 {
			t.Fatalf("client config %s must be a non-empty file", p)
		}
	}

	entries, err := os.ReadDir(clientsDir)
	if err != nil {
		t.Fatalf("readdir %s: %v", clientsDir, err)
	}

	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		raw := readRepoFile(t, root, "docs/clients/"+name)
		switch filepath.Ext(name) {
		case ".json":
			srv := parseClientJSON(t, name, raw)
			validateClientServerSpec(t, name, srv)
		case ".toml":
			srv := parseClientTOML(t, name, raw)
			validateClientServerSpec(t, name, srv)
		}
	}
}

func parseClientJSON(t *testing.T, name, raw string) clientServerSpec {
	t.Helper()
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("%s: invalid JSON: %v", name, err)
	}

	var serversRaw json.RawMessage
	if v, ok := doc["mcpServers"]; ok {
		serversRaw = v
	} else if v, ok := doc["servers"]; ok {
		serversRaw = v
	} else {
		t.Fatalf("%s: missing top-level mcpServers or servers key", name)
	}

	var servers map[string]clientServerSpec
	if err := json.Unmarshal(serversRaw, &servers); err != nil {
		t.Fatalf("%s: invalid servers map: %v", name, err)
	}

	srv, ok := servers["threads-instagram-mcp"]
	if !ok {
		t.Fatalf("%s: must declare server named threads-instagram-mcp", name)
	}
	return srv
}

func parseClientTOML(t *testing.T, name, raw string) clientServerSpec {
	t.Helper()
	sections, err := parseSimpleTOML(raw)
	if err != nil {
		t.Fatalf("%s: invalid TOML: %v", name, err)
	}
	sec, ok := sections["mcp_servers.threads-instagram-mcp"]
	if !ok {
		t.Fatalf("%s: missing [mcp_servers.threads-instagram-mcp] section", name)
	}

	cmdVal, ok := sec["command"].(string)
	if !ok || cmdVal == "" {
		t.Fatalf("%s: missing string command in [mcp_servers.threads-instagram-mcp]", name)
	}
	argsVal, ok := sec["args"].([]string)
	if !ok {
		t.Fatalf("%s: missing string array args in [mcp_servers.threads-instagram-mcp]", name)
	}
	return clientServerSpec{
		Command: cmdVal,
		Args:    argsVal,
	}
}

func validateClientServerSpec(t *testing.T, name string, srv clientServerSpec) {
	t.Helper()
	switch srv.Command {
	case "npx":
		if len(srv.Args) < 3 || srv.Args[0] != "-y" || srv.Args[1] != "threads-instagram-mcp" || srv.Args[2] != "serve" {
			t.Fatalf("%s: npx command must start with args [-y, threads-instagram-mcp, serve, ...], got %v", name, srv.Args)
		}
	case "threads-instagram-mcp":
		if len(srv.Args) < 1 || srv.Args[0] != "serve" {
			t.Fatalf("%s: threads-instagram-mcp command must start with arg serve, got %v", name, srv.Args)
		}
	default:
		t.Fatalf("%s: unexpected command %q (want npx or threads-instagram-mcp)", name, srv.Command)
	}

	hasFlag := false
	for _, a := range srv.Args {
		if strings.HasPrefix(a, "--") {
			hasFlag = true
			break
		}
	}
	if !hasFlag {
		t.Fatalf("%s: args %v must include at least one --flag", name, srv.Args)
	}
}

// parseSimpleTOML parses basic TOML tables with string and string-array values using stdlib only.
func parseSimpleTOML(raw string) (map[string]map[string]any, error) {
	out := make(map[string]map[string]any)
	curSection := ""
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")

	for lineNo, line := range lines {
		cleaned := stripTOMLComment(line)
		trimmed := strings.TrimSpace(cleaned)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "[") {
			if !strings.HasSuffix(trimmed, "]") {
				return nil, fmt.Errorf("line %d: unterminated table header", lineNo+1)
			}
			curSection = strings.TrimSpace(trimmed[1 : len(trimmed)-1])
			if curSection == "" {
				return nil, fmt.Errorf("line %d: empty table header", lineNo+1)
			}
			if _, ok := out[curSection]; !ok {
				out[curSection] = make(map[string]any)
			}
			continue
		}
		k, v, ok := strings.Cut(trimmed, "=")
		if !ok {
			return nil, fmt.Errorf("line %d: expected key = value", lineNo+1)
		}
		key := strings.TrimSpace(k)
		valStr := strings.TrimSpace(v)
		if key == "" {
			return nil, fmt.Errorf("line %d: empty key", lineNo+1)
		}
		if curSection == "" {
			out[""] = make(map[string]any)
		}
		val, err := parseTOMLValue(valStr)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNo+1, err)
		}
		out[curSection][key] = val
	}
	return out, nil
}

func stripTOMLComment(line string) string {
	inQuote := false
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && inQuote {
			escaped = true
			continue
		}
		if c == '"' {
			inQuote = !inQuote
			continue
		}
		if c == '#' && !inQuote {
			return line[:i]
		}
	}
	return line
}

func parseTOMLValue(raw string) (any, error) {
	if strings.HasPrefix(raw, `"`) {
		var s string
		if err := json.Unmarshal([]byte(raw), &s); err != nil {
			return nil, fmt.Errorf("invalid string literal %s: %w", raw, err)
		}
		return s, nil
	}
	if strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]") {
		var arr []string
		if err := json.Unmarshal([]byte(raw), &arr); err != nil {
			return nil, fmt.Errorf("invalid string array %s: %w", raw, err)
		}
		return arr, nil
	}
	return nil, fmt.Errorf("unsupported TOML value %s", raw)
}
