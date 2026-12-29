# Client Configurations

*Читать на русском: [clients.ru.md](clients.ru.md)*

Copy-paste 1.0 configs for all supported MCP clients live under `docs/clients/`. Every stdio config launches `npx -y threads-instagram-mcp serve --mode=local` (you can replace `"npx"` with `"threads-instagram-mcp"` and drop `"-y", "threads-instagram-mcp"` if you installed the native binary directly).

## Zero-Friction CLI Installer

Use the built-in `install` subcommand to configure any of the 5 local MCP clients (`claude-desktop`, `claude-code`, `cursor`, `vscode`, `codex`) automatically. Existing sibling servers and unrelated settings are preserved, a timestamped `.bak` backup is written before modifying an existing file, and updates are written atomically.

Pass `--dry-run` to preview a unified diff without touching disk, `--tools=<list>` to pin a tool allowlist, `--config-path=<path>` to target a custom file, or `--binary=<cmd>` to override the executable name.

```sh
threads-instagram-mcp install claude-desktop
threads-instagram-mcp install cursor --readonly
threads-instagram-mcp install vscode --enable-ig-dm
threads-instagram-mcp install codex --toolsets=threads.read,threads.write
```

## Direct CLI Tool Runner

Use the `call` subcommand to invoke any MCP tool directly from the terminal through the exact in-process server, vault, `--readonly` filter, and human confirmation gate. Pass JSON input via `--args='{"...": "..."}'` or `--args-file=PATH` (mutually exclusive), add `--dry-run` for non-mutating preflight checks, and add `--json` for machine-readable output.

Write and destructive tools require interactive TTY confirmation and fail closed with exit code `5` in non-interactive shells. Exit codes are deterministic: `0` ok, `2` invalid input/unknown tool, `3` auth/scope/reauth required, `4` quota/rate limit, `5` confirmation required/denied or policy violation, `6` upstream/circuit-open/unavailable.

```sh
threads-instagram-mcp call server_diagnostics --json
threads-instagram-mcp call accounts_list --readonly --json
```

## Claude Desktop

Config file:
- macOS: `~/Library/Application Support/Claude/claude_desktop_config.json`
- Linux: `~/.config/Claude/claude_desktop_config.json`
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
