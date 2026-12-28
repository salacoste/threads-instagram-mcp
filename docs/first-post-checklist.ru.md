# Чек-лист первого поста

*Read in English: [first-post-checklist.md](first-post-checklist.md)*

Выполняйте шаги по порядку от установки до первой подтверждённой публикации в Threads и фиксируйте время в таблице внизу страницы.

## 1. Установка `threads-instagram-mcp`

Установите сервер через `npx`, Homebrew, Docker, MCPB или бинарный файл из GitHub Releases и проверьте отклик:

```sh
threads-instagram-mcp --version
```

Expected: команда выводит `threads-instagram-mcp <version> commit <sha> mcp-eras 2026-07-28,2025-11-25` и завершается с кодом `0`.

## 2. Создание 256-битного ключа KEK

Создайте файл ключа шифрования (KEK) с правами `0600` (либо сохраните 32-байтный base64-ключ в системном keyring или `THREADS_INSTAGRAM_MCP_KEK`):

```sh
mkdir -p ~/.threads-instagram-mcp
head -c 32 /dev/urandom | base64 > ~/.threads-instagram-mcp/kek.key
chmod 600 ~/.threads-instagram-mcp/kek.key
```

Expected: файл `~/.threads-instagram-mcp/kek.key` существует и имеет права `0600`.

## 3. Подключение аккаунта Meta Threads

Выполните [Настройку Meta App](meta-app-setup.ru.md) и импортируйте долгоживущий токен через `stdin` (либо подключитесь через OAuth в режиме `remote`):

```sh
printf '%s\n' 'EXAMPLE_THREADS_TOKEN' | threads-instagram-mcp accounts import \
  --platform=threads \
  --kek-file="$HOME/.threads-instagram-mcp/kek.key" \
  --token-stdin \
  --label=EXAMPLE_HANDLE
```

Expected: выводится JSON с полями `"platform": "threads"`, `"status": "active"` и `"missing_scopes": []` без утечки самого токена.

## 4. Предполётная проверка через `doctor`

Перед запуском MCP-клиента и публикацией выполните полную диагностику:

```sh
threads-instagram-mcp doctor --check=all --kek-file="$HOME/.threads-instagram-mcp/kek.key"
```

Expected: команда завершается с кодом `0` и статусом `[ok]` для `config_ok`, `kek_ok`, `store_ok`, `accounts_ok`, `tokens_grant_ok`, `quota_ok` и `audit_chain_ok`.

## 5. Настройка MCP-клиента

Скопируйте подходящий конфиг из [Конфигураций клиентов](clients.ru.md) (`docs/clients/`) в ваш MCP-клиент и перезапустите его.

Expected: клиент запускает `threads-instagram-mcp serve --mode=local` и видит инструменты, включая `server_diagnostics`, `threads_me` и `threads_post`.

## 6. Проверка инструментов чтения

Попросите клиент вызвать `server_diagnostics` и `threads_me` (инструменты чтения не требуют подтверждения).

Expected: `server_diagnostics` сообщает о готовности базы и аккаунта, а `threads_me` возвращает профиль `@EXAMPLE_HANDLE`.

## 7. Предпросмотр и подтверждение `threads_post`

Попросите клиент опубликовать тестовый пост через `threads_post` (можно начать с `dry_run: true` для предпросмотра, затем выполнить без `dry_run` и подтвердить через [канал подтверждения](confirm-channels.ru.md) вашего клиента).

Expected: появляется запрос подтверждения человеком (`mrtr`, `elicitation`, `approval_link` или опциональный `tool_code`); после одобрения `threads_post` возвращает `post_id` и `permalink`.

## 8. Проверка опубликованного поста и цепочки аудита

Откройте полученную ссылку `permalink` в Threads (или вызовите `threads_get_post`) и проверьте целостность локального журнала аудита:

```sh
threads-instagram-mcp audit verify
```

Expected: пост отображается в Threads, а `audit verify` завершается с кодом `0` и выводом `"ok": true`.

## Журнал времени

| Step | Started | Finished | Notes |
|---|---|---|---|
| 1 | | | |
| 2 | | | |
| 3 | | | |
| 4 | | | |
| 5 | | | |
| 6 | | | |
| 7 | | | |
| 8 | | | |
