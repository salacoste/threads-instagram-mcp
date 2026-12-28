# Client Configurations

*Читать на русском: [clients.ru.md](clients.ru.md)*

Copy-paste 1.0 configs for all supported MCP clients live under `docs/clients/`. Every stdio config launches `npx -y threads-instagram-mcp serve --mode=local` (you can replace `"npx"` with `"threads-instagram-mcp"` and drop `"-y", "threads-instagram-mcp"` if you installed the native binary directly).

## Claude Desktop

Config file:
- macOS: `~/Library/Application Support/Claude/claude_desktop_config.json`
- Windows: `%APPDATA%\Claude\claude_desktop_config.json`

Ready file: [claude-desktop.json](clients/claude-desktop.json)

```json
{
  "mcpServers": {
    "threads-instagram-mcp": {
      "command": "npx",
      "args": [
        "-y",
        "threads-instagram-mcp",
        "serve",
        "--mode=local"
      ]
    }
  }
}
```

## Claude Code

Config file: `.mcp.json` in your project root (or `~/.claude.json` for user scope).

Ready file: [claude-code.json](clients/claude-code.json)

```json
{
  "mcpServers": {
    "threads-instagram-mcp": {
      "command": "npx",
      "args": [
        "-y",
        "threads-instagram-mcp",
        "serve",
        "--mode=local"
      ]
    }
  }
}
```

## Cursor

Config file: `.cursor/mcp.json` in your project (or `~/.cursor/mcp.json` globally).

Ready file: [cursor.json](clients/cursor.json)

```json
{
  "mcpServers": {
    "threads-instagram-mcp": {
      "command": "npx",
      "args": [
        "-y",
        "threads-instagram-mcp",
        "serve",
        "--mode=local"
      ]
    }
  }
}
```

## VS Code

Config file: `.vscode/mcp.json` in your workspace (or user `mcp.json`).

Ready file: [vscode.json](clients/vscode.json)

```json
{
  "servers": {
    "threads-instagram-mcp": {
      "type": "stdio",
      "command": "npx",
      "args": [
        "-y",
        "threads-instagram-mcp",
        "serve",
        "--mode=local"
      ]
    }
  }
}
```

## Codex CLI

Config file: `~/.codex/config.toml`

Ready file: [codex.toml](clients/codex.toml)

```toml
[mcp_servers.threads-instagram-mcp]
command = "npx"
args = ["-y", "threads-instagram-mcp", "serve", "--mode=local"]
```

## ChatGPT (Remote MCP Connector)

ChatGPT connects to a remote HTTPS server (`--mode=remote`) using OAuth 2.1 + PKCE rather than local stdio. Follow [chatgpt-remote.md](clients/chatgpt-remote.md) for the full remote connector setup.
