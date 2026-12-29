# threads-instagram-mcp

[![CI](https://github.com/salacoste/threads-instagram-mcp/actions/workflows/ci.yml/badge.svg)](https://github.com/salacoste/threads-instagram-mcp/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Go 1.27](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white)](go.mod)
[![MCP Registry](https://img.shields.io/badge/MCP_Registry-io.github.salacoste%2Fthreads--instagram--mcp-7c3aed)](server.json)
[![GitHub Pages](https://img.shields.io/badge/Docs-GitHub_Pages-0ea5e9?logo=githubpages&logoColor=white)](https://salacoste.github.io/threads-instagram-mcp/)

*Read in English: [README.md](README.md) · Сайт: [salacoste.github.io/threads-instagram-mcp](https://salacoste.github.io/threads-instagram-mcp/) ([EN](https://salacoste.github.io/threads-instagram-mcp/en/) · [RU](https://salacoste.github.io/threads-instagram-mcp/ru/) · [ES](https://salacoste.github.io/threads-instagram-mcp/es/) · [PT](https://salacoste.github.io/threads-instagram-mcp/pt/))*

`threads-instagram-mcp` — локальный сервер **Model Context Protocol (MCP)** на Go для работы с **Threads** и **Instagram** через **Meta Graph API**. Созданный для **Claude**, **Cursor**, **VS Code**, **Codex** и **ChatGPT**, он включает **55 инструментов MCP** в 15 наборах, **6 промптов MCP** и **6 ресурсов MCP** (включая `threads-instagram-mcp://platform-limits`), обеспечивая безопасную публикацию с обязательным подтверждением человеком (Trial Reels, коллаборации, отложенные посты, кросс-репост), поиск и discovery, модерацию ответов и комментариев, параллельную аналитику, контроль квот, опциональные Instagram DM (`ig_dm_*` и `ig_private_reply`), подпись `appsecret_proof` и проверяемый журнал аудита с шифрованием AES-256-GCM, поддержкой SQLite WAL / PostgreSQL 17 и строгими настройками безопасности по умолчанию.

## Возможности

- **55 инструментов, 6 промптов и 6 ресурсов MCP** для Threads, Instagram, поиска, аналитики, медиа, аккаунтов, операций и опциональных Instagram DM ([Индекс для LLM](llms.txt) · [Руководство для агентов](AGENTS.md))
- **Режимы local stdio, локального HTTP-демона и удалённого HTTPS-сервера** ([Режимы работы](docs/modes.ru.md))
- **Обязательное подтверждение человеком** для каждой операции записи и удаления ([Каналы подтверждения](docs/confirm-channels.ru.md))
- **Конвертное шифрование (AES-256-GCM)** токенов и секретов с 256-битным ключом KEK в системном хранилище ключей, переменной окружения или файле с правами `0600`
- **Журнал аудита с цепочкой хэшей** (`audit verify`) и автоматические предохранители записи по аккаунтам (`breaker reset`)
- **Встроенная диагностика** (`doctor`): конфигурация, KEK, SQLite WAL, аккаунты, 90-дневные гранты, правило `2027-03-22`, проверка медиа, квоты и безопасность remote-режима ([Справочник doctor](docs/doctor.ru.md))

## Установка

### npx (Node.js >= 18)

```sh
npx -y threads-instagram-mcp serve --mode=local
```

### Docker

```sh
docker run -i ghcr.io/salacoste/threads-instagram-mcp:1.1.0 serve --mode=local
```

### Homebrew (macOS / Linux)

```sh
brew install salacoste/tap/threads-instagram-mcp
threads-instagram-mcp --version
```

### Пакет MCPB (Claude Desktop)

Скачайте `threads-instagram-mcp_<os>_<arch>.mcpb` со страницы [GitHub Releases](https://github.com/salacoste/threads-instagram-mcp/releases) и откройте файл в Claude Desktop.

### Бинарный файл из GitHub Releases

Скачайте архив для вашей ОС/архитектуры и файл `checksums.txt` со страницы [GitHub Releases](https://github.com/salacoste/threads-instagram-mcp/releases), проверьте SHA-256 сумму, распакуйте `threads-instagram-mcp` и добавьте его в `PATH`.

## Быстрый старт

1. Выполните [Настройку Meta App](docs/meta-app-setup.ru.md), чтобы создать приложение Meta или импортировать долгоживущий токен Threads.
2. Создайте 256-битный KEK и импортируйте токен аккаунта без передачи секретов в аргументах командной строки:

```sh
head -c 32 /dev/urandom | base64 > ~/.threads-instagram-mcp/kek.key
chmod 600 ~/.threads-instagram-mcp/kek.key
printf '%s\n' 'EXAMPLE_THREADS_TOKEN' | threads-instagram-mcp accounts import --platform=threads --kek-file="$HOME/.threads-instagram-mcp/kek.key" --token-stdin --label=EXAMPLE_HANDLE
```

3. Проверьте готовность командой `doctor`:

```sh
threads-instagram-mcp doctor --check=all --kek-file="$HOME/.threads-instagram-mcp/kek.key"
```

4. Подключите сервер к вашему MCP-клиенту по инструкции [Конфигурации клиентов](docs/clients.ru.md) и пройдите [Чек-лист первого поста](docs/first-post-checklist.ru.md).

## Руководства

- [Настройка Meta App](docs/meta-app-setup.ru.md) — создание Meta App, приглашение Threads Tester, требуемые scopes, HTTPS redirect URI, локальный туннель и `accounts import`
- [Meta App Review и запуск в Live Mode](docs/meta-app-review.ru.md) — матрица Standard и Advanced Access для `unified`, `fb_login_page` и `ig_login`, агентская модель, Business Verification, сценарий скринкаста из 7 шагов и шаблон для ревьюера
- [Руководство по Instagram Direct Messages](docs/guides/instagram-dms.ru.md) — опциональный `--enable-ig-dm`, 24-часовое окно DM, 7-дневный `ig_private_reply` (comment-to-DM) и тег `HUMAN_AGENT`
- [Юридические шаблоны для Live Mode](docs/legal/privacy-policy-template.md) — политика конфиденциальности и [инструкции по удалению данных](docs/legal/data-deletion-template.md) за 5 минут
- [Чек-лист первого поста](docs/first-post-checklist.ru.md) — пошаговая проверка от установки до первой публикации
- [Конфигурации клиентов](docs/clients.ru.md) — готовые конфиги для Claude Desktop, Claude Code, Cursor, VS Code, Codex CLI и ChatGPT remote
- [Каналы подтверждения](docs/confirm-channels.ru.md) — `mrtr`, `elicitation`, `approval_link`, `tool_code`, `scheduled` и `deny`
- [Справочник doctor](docs/doctor.ru.md) — все диагностические коды `doctor` и способы исправления
- [Режимы работы](docs/modes.ru.md) — `local`, `local-daemon` и `remote`
- [Руководство для агентов](AGENTS.md) и [llms.txt](llms.txt) — классы безопасности инструментов, `dry_run`, правила недоверенного контента и полный каталог из 55 инструментов, 6 промптов и 6 ресурсов

## Кратко о безопасности

- **Токены не хранятся в открытом виде**: токены Meta шифруются 256-битным KEK (`OS keyring` -> `THREADS_INSTAGRAM_MCP_KEK` -> файл `--kek-file` с правами `0600`) и никогда не принимаются через флаг `--token`.
- **Запрет скрытой записи**: каждый инструмент класса `write` или `destructive` требует подтверждения человеком; флаг `--readonly` полностью отключает инструменты записи и удаления.
- **Защита от SSRF и утечек секретов**: исходящие URL медиафайлов и все логи/ошибки очищаются через реестр секретов; браузерная автоматизация не используется.
- **Жёсткие проверки для daemon и remote**: `daemon` слушает только loopback с проверкой `Host`/`Origin`/Bearer; `remote` требует `https://` в `--public-url`, настроенный KEK и OAuth 2.1 + PKCE.
