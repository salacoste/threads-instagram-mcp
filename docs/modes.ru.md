# Режимы работы

*Read in English: [modes.md](modes.md)*

`threads-instagram-mcp` поддерживает три режима работы, задаваемых через флаг `--mode`, переменную `THREADS_INSTAGRAM_MCP_MODE` или ключ `mode:` в YAML-конфигурации.

## local (`--mode=local`)

Режим по умолчанию. Сервер работает по протоколу MCP `stdio` для одного настольного или консольного клиента.

- **Транспорт**: `stdio` (JSON-RPC через stdin/stdout; все логи выводятся строго в stderr).
- **База данных**: SQLite в режиме WAL (по умолчанию `~/.threads-instagram-mcp/data.db`, настраивается через `--db-path`).
- **KEK**: определяется автоматически через системное хранилище ключей (`threads-instagram-mcp/kek`), переменную `THREADS_INSTAGRAM_MCP_KEK` или `--kek-file`.
- **Подтверждение**: использует `mrtr` (2026-07-28) или `elicitation` (2025-11-25), если поддерживается клиентом, либо опциональный `tool_code` (`--confirm-tool-code`) для операций класса `write`.

```sh
threads-instagram-mcp serve --mode=local
```

## local-daemon (`--mode=daemon`)

Запускает локальный HTTP-сервер MCP строго на loopback-интерфейсе для клиентов и скриптов, подключающихся по HTTP вместо stdio.

- **Значение флага**: передавайте `--mode=daemon` (в архитектурной документации этот режим называется `local-daemon`).
- **Защита адреса привязки**: `--bind` по умолчанию равен `127.0.0.1` и допускает только loopback-адреса (`127.0.0.1`, `localhost`, `::1`); любые не-loopback адреса отклоняются при старте. Порт по умолчанию — `8765` (переопределяется через `--port`).
- **Bearer-токен**: создайте или получите 256-битный (43 символа base64url) bearer-токен из зашифрованного хранилища:

```sh
threads-instagram-mcp daemon token --kek-file="$HOME/.threads-instagram-mcp/kek.key"
```

Передайте `--rotate`, чтобы перевыпустить токен. Клиенты обязаны отправлять заголовок `Authorization: Bearer <token>`.

- **Проверка Host и Origin**: `DaemonGuard` отклоняет любой заголовок `Host`, отличный от `127.0.0.1:<port>` или `localhost:<port>` (защита от DNS rebinding), отклоняет `Sec-Fetch-Site: cross-site`, а при наличии заголовка `Origin` требует точного совпадения с `http://127.0.0.1:<port>` или `http://localhost:<port>`. Запросы без `Origin` (например, от CLI или небраузерных HTTP-клиентов) разрешаются при валидном bearer-токене.
- **Подтверждение**: использует `mrtr` или stateful `elicitation`. Канал `tool_code` в режиме `daemon` отключён.

```sh
threads-instagram-mcp serve --mode=daemon --bind=127.0.0.1 --port=8765 --kek-file="$HOME/.threads-instagram-mcp/kek.key"
```

## remote (`--mode=remote`)

Запускает многопользовательский HTTPS-сервер MCP с OAuth 2.1 + PKCE, метаданными защищённого ресурса (RFC 9728) и подтверждением операций в браузере через `approval_link`.

- **Обязательный `--public-url`**: должен быть `https://` URL (например `https://mcp.example.com`). Сервер откажется запускаться, если `--public-url` не задан или не использует `https://` (за исключением тестового флага `--allow-insecure-public-url`).
- **Обязательный KEK**: remote-режим требует рабочий ключ KEK через `--kek-file` / `THREADS_INSTAGRAM_MCP_KEK_FILE`, `THREADS_INSTAGRAM_MCP_KEK` или системный keyring; при его отсутствии запуск завершается ошибкой.
- **OAuth 2.1 и федерация с Meta**: публикуются эндпоинты `/.well-known/oauth-protected-resource`, `/.well-known/oauth-authorization-server`, `/authorize`, `/token`, `/register`, `/oauth/meta/callback`, `/mcp`, `/approve/*`, `/webhooks/threads`, `/webhooks/instagram` и `/metrics` (защищённый через `--metrics-token`).
- **Флаги Meta App**: укажите `--meta-app-id` и `--meta-app-secret` (и `--webhook-verify-token` при использовании вебхуков).
- **Подтверждение**: использует `mrtr` или `elicitation`, если клиент поддерживает встроенные формы, иначе переходит на `approval_link` (`https://<public-url>/approve/<token>`).

```sh
threads-instagram-mcp serve \
  --mode=remote \
  --public-url=https://mcp.example.com \
  --bind=127.0.0.1 \
  --port=8080 \
  --kek-file=/etc/threads-instagram-mcp/kek.key \
  --meta-app-id=EXAMPLE_META_APP_ID \
  --meta-app-secret=EXAMPLE_META_APP_SECRET \
  --metrics-token=EXAMPLE_METRICS_TOKEN
```
