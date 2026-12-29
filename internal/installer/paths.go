// Package installer writes and updates MCP client configuration files
// (Claude Desktop, Claude Code, Cursor, VS Code, Codex CLI) with diff preview,
// timestamped backups, and atomic writes.
package installer

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ServerName is the MCP server key written into client configuration files.
const ServerName = "threads-instagram-mcp"

// Canonical supported MCP client identifiers.
const (
	ClientClaudeDesktop = "claude-desktop"
	ClientClaudeCode    = "claude-code"
	ClientCursor        = "cursor"
	ClientVSCode        = "vscode"
	ClientCodex         = "codex"
)

// ErrUnsupportedClient is returned when an unknown client identifier is requested.
var ErrUnsupportedClient = errors.New("unsupported client")

// ErrInvalidConfig is returned when an existing client config file is corrupt or has an invalid structure.
var ErrInvalidConfig = errors.New("invalid client config")

type clientFormat string

const (
	formatJSON clientFormat = "json"
	formatTOML clientFormat = "toml"
)

type clientSpec struct {
	name       string
	format     clientFormat
	serversKey string // "mcpServers" or "servers" for JSON clients
	includeStd bool   // true for vscode ("type": "stdio")
}

var clientSpecs = map[string]clientSpec{
	ClientClaudeDesktop: {
		name:       ClientClaudeDesktop,
		format:     formatJSON,
		serversKey: "mcpServers",
	},
	ClientClaudeCode: {
		name:       ClientClaudeCode,
		format:     formatJSON,
		serversKey: "mcpServers",
	},
	ClientCursor: {
		name:       ClientCursor,
		format:     formatJSON,
		serversKey: "mcpServers",
	},
	ClientVSCode: {
		name:       ClientVSCode,
		format:     formatJSON,
		serversKey: "servers",
		includeStd: true,
	},
	ClientCodex: {
		name:   ClientCodex,
		format: formatTOML,
	},
}

// SupportedClients returns the canonical list of supported MCP client identifiers.
func SupportedClients() []string {
	return []string{
		ClientClaudeDesktop,
		ClientClaudeCode,
		ClientCursor,
		ClientVSCode,
		ClientCodex,
	}
}

// IsValidClient reports whether client is one of the 5 supported canonical client IDs.
func IsValidClient(client string) bool {
	_, ok := clientSpecs[normalizeClient(client)]
	return ok
}

func normalizeClient(client string) string {
	return strings.ToLower(strings.TrimSpace(client))
}

func lookupClient(client string) (clientSpec, error) {
	norm := normalizeClient(client)
	spec, ok := clientSpecs[norm]
	if !ok {
		return clientSpec{}, fmt.Errorf("%w %q (supported: %s)", ErrUnsupportedClient, client, strings.Join(SupportedClients(), ", "))
	}
	return spec, nil
}

// DefaultConfigPath resolves the default configuration file path for client on the current OS.
func DefaultConfigPath(client string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return DefaultConfigPathFor(client, runtime.GOOS, home, os.Getenv("APPDATA"))
}

// DefaultConfigPathFor resolves the default configuration file path for a given OS, home directory, and APPDATA.
func DefaultConfigPathFor(client, goos, home, appData string) (string, error) {
	spec, err := lookupClient(client)
	if err != nil {
		return "", err
	}

	switch spec.name {
	case ClientClaudeDesktop:
		switch goos {
		case "darwin":
			return filepath.Join(home, "Library", "Application Support", "Claude", "claude_desktop_config.json"), nil
		case "windows":
			base := strings.TrimSpace(appData)
			if base == "" {
				base = filepath.Join(home, "AppData", "Roaming")
			}
			return filepath.Join(base, "Claude", "claude_desktop_config.json"), nil
		default:
			return filepath.Join(home, ".config", "Claude", "claude_desktop_config.json"), nil
		}

	case ClientClaudeCode:
		return filepath.Join(home, ".claude.json"), nil

	case ClientCursor:
		return filepath.Join(home, ".cursor", "mcp.json"), nil

	case ClientVSCode:
		switch goos {
		case "darwin":
			return filepath.Join(home, "Library", "Application Support", "Code", "User", "mcp.json"), nil
		case "windows":
			base := strings.TrimSpace(appData)
			if base == "" {
				base = filepath.Join(home, "AppData", "Roaming")
			}
			return filepath.Join(base, "Code", "User", "mcp.json"), nil
		default:
			return filepath.Join(home, ".config", "Code", "User", "mcp.json"), nil
		}

	case ClientCodex:
		return filepath.Join(home, ".codex", "config.toml"), nil

	default:
		return "", fmt.Errorf("%w %q", ErrUnsupportedClient, client)
	}
}
