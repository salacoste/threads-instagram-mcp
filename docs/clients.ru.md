# Конфигурации клиентов

*Read in English: [clients.md](clients.md)*

Готовые к копированию конфигурации 1.0 для всех поддерживаемых MCP-клиентов находятся в каталоге `docs/clients/`. Каждый stdio-конфиг запускает `npx -y threads-instagram-mcp serve --mode=local` (вы можете заменить `"npx"` на `"threads-instagram-mcp"` и убрать `"-y", "threads-instagram-mcp"`, если установили бинарный файл напрямую).

## Автоматическая установка через CLI

Встроенная подкоманда `install` автоматически настраивает любой из 5 локальных MCP-клиентов (`claude-desktop`, `claude-code`, `cursor`, `vscode`, `codex`). Существующие серверы и прочие настройки сохраняются, перед изменением файла создаётся резервная копия `.bak` с меткой времени, а запись выполняется атомарно.

Передайте `--dry-run` для предпросмотра diff без записи на диск, `--tools=<list>` для ограничения списка инструментов, `--config-path=<path>` для нестандартного пути или `--binary=<cmd>` для переопределения имени исполняемого файла.

```sh
threads-instagram-mcp install claude-desktop
threads-instagram-mcp install cursor --readonly
threads-instagram-mcp install vscode --enable-ig-dm
threads-instagram-mcp install codex --toolsets=threads.read,threads.write
```

## Прямой запуск инструментов из CLI

Подкоманда `call` вызывает любой MCP-инструмент напрямую из терминала через тот же in-process сервер, хранилище секретов, фильтр `--readonly` и шлюз подтверждения человеком. Аргументы передаются в JSON через `--args='{"...": "..."}'` или `--args-file=PATH` (взаимоисключающие флаги); `--dry-run` выполняет проверку без изменений, а `--json` выводит машиночитаемый JSON.

Инструменты записи и удаления требуют интерактивного подтверждения в TTY и безопасно завершаются с кодом `5` в неинтерактивной оболочке. Коды возврата детерминированы: `0` — успех, `2` — неверный ввод или неизвестный инструмент, `3` — требуется авторизация или права доступа, `4` — превышена квота или лимит запросов, `5` — требуется/отклонено подтверждение или нарушение политики, `6` — ошибка Meta API, разомкнутый предохранитель или недоступность сервиса.

```sh
threads-instagram-mcp call server_diagnostics --json
threads-instagram-mcp call accounts_list --readonly --json
```

## Claude Desktop

Файл конфигурации:
- macOS: `~/Library/Application Support/Claude/claude_desktop_config.json`
- Linux: `~/.config/Claude/claude_desktop_config.json`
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
