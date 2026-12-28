# Deployment Modes

*Читать на русском: [modes.ru.md](modes.ru.md)*

`threads-instagram-mcp` supports three runtime modes selected via `--mode`, `THREADS_INSTAGRAM_MCP_MODE`, or `mode:` in YAML config.

## local (`--mode=local`)

Default mode. The server runs over MCP `stdio` for a single desktop or CLI client.

- **Transport**: `stdio` (newline-delimited JSON-RPC on stdin/stdout; logs go strictly to stderr).
- **Database**: SQLite in WAL mode (defaults to `~/.threads-instagram-mcp/data.db`, configurable via `--db-path`).
- **KEK**: Resolved automatically via OS keyring (`threads-instagram-mcp/kek`), `THREADS_INSTAGRAM_MCP_KEK`, or `--kek-file`.
- **Confirmation**: Uses `mrtr` (2026-07-28) or `elicitation` (2025-11-25) when supported by the client, or opt-in `tool_code` (`--confirm-tool-code`) for `write` operations.

```sh
threads-instagram-mcp serve --mode=local
```

## local-daemon (`--mode=daemon`)

Runs a local HTTP MCP endpoint on loopback only for clients or local workflows that connect over HTTP instead of stdio.

- **Flag value**: Pass `--mode=daemon` (referred to as `local-daemon` in architecture docs).
- **Loopback bind guard**: `--bind` defaults to `127.0.0.1` and accepts only loopback hosts (`127.0.0.1`, `localhost`, `::1`); non-loopback addresses are rejected at startup. Default port is `8765` (override with `--port`).
- **Bearer token**: Generate or load the 256-bit (43-char base64url) bearer token stored encrypted in the vault:

```sh
threads-instagram-mcp daemon token --kek-file="$HOME/.threads-instagram-mcp/kek.key"
```

Pass `--rotate` to replace the bearer token. Clients must send `Authorization: Bearer <token>`.

- **Host and Origin validation**: `DaemonGuard` rejects any `Host` header other than `127.0.0.1:<port>` or `localhost:<port>` (DNS rebinding protection), rejects `Sec-Fetch-Site: cross-site`, and if an `Origin` header is present, requires it to be exactly `http://127.0.0.1:<port>` or `http://localhost:<port>`. Requests without an `Origin` header (for example CLI/non-browser HTTP clients) are allowed when the bearer token is valid.
- **Confirmation**: Uses `mrtr` or stateful `elicitation`. `tool_code` is disabled in `daemon` mode.

```sh
threads-instagram-mcp serve --mode=daemon --bind=127.0.0.1 --port=8765 --kek-file="$HOME/.threads-instagram-mcp/kek.key"
```

## remote (`--mode=remote`)

Runs a multi-user HTTPS MCP server with OAuth 2.1 + PKCE, RFC 9728 Protected Resource Metadata, and browser-based `approval_link` confirmation.

- **Required `--public-url`**: Must be an `https://` URL (for example `https://mcp.example.com`). Startup fails closed if `--public-url` is missing or not `https://` (except `--allow-insecure-public-url` for local tests).
- **Required KEK**: Remote mode requires an explicit working KEK via `--kek-file` / `THREADS_INSTAGRAM_MCP_KEK_FILE`, `THREADS_INSTAGRAM_MCP_KEK`, or the OS keyring; startup fails closed if unavailable.
- **OAuth 2.1 & Meta Federation**: Exposes `/.well-known/oauth-protected-resource`, `/.well-known/oauth-authorization-server`, `/authorize`, `/token`, `/register`, `/oauth/meta/callback`, `/mcp`, `/approve/*`, `/webhooks/threads`, `/webhooks/instagram`, and `/metrics` (protected by `--metrics-token`).
- **Meta App flags**: Provide `--meta-app-id` and `--meta-app-secret` (and `--webhook-verify-token` if using webhooks).
- **Confirmation**: Uses `mrtr` or `elicitation` if the client supports inline forms, otherwise falls back to `approval_link` (`https://<public-url>/approve/<token>`).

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
