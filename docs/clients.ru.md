# Конфигурации клиентов

*Read in English: [clients.md](clients.md)*

Готовые к копированию конфигурации 1.0 для всех поддерживаемых MCP-клиентов находятся в каталоге `docs/clients/`. Каждый stdio-конфиг запускает `npx -y threads-instagram-mcp serve --mode=local` (вы можете заменить `"npx"` на `"threads-instagram-mcp"` и убрать `"-y", "threads-instagram-mcp"`, если установили бинарный файл напрямую).

## Claude Desktop

Файл конфигурации:
- macOS: `~/Library/Application Support/Claude/claude_desktop_config.json`
- Windows: `%APPDATA%\Claude\claude_desktop_config.json`

Готовый файл: [claude-desktop.json](clients/claude-desktop.json)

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

Файл конфигурации: `.mcp.json` в корне проекта (или `~/.claude.json` для глобального уровня).

Готовый файл: [claude-code.json](clients/claude-code.json)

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

Файл конфигурации: `.cursor/mcp.json` в проекте (или `~/.cursor/mcp.json` глобально).

Готовый файл: [cursor.json](clients/cursor.json)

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

Файл конфигурации: `.vscode/mcp.json` в рабочей области (или пользовательский `mcp.json`).

Готовый файл: [vscode.json](clients/vscode.json)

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

Файл конфигурации: `~/.codex/config.toml`

Готовый файл: [codex.toml](clients/codex.toml)

```toml
[mcp_servers.threads-instagram-mcp]
command = "npx"
args = ["-y", "threads-instagram-mcp", "serve", "--mode=local"]
```

## ChatGPT (удалённый MCP-коннектор)

ChatGPT подключается к удалённому HTTPS-серверу (`--mode=remote`) через OAuth 2.1 + PKCE вместо локального stdio. Подробная инструкция по настройке приведена в [chatgpt-remote.md](clients/chatgpt-remote.md).
