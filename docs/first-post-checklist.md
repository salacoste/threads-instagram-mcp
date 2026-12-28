# First-Post Checklist

*Читать на русском: [first-post-checklist.ru.md](first-post-checklist.ru.md)*

Follow these steps in order to go from zero to your first human-confirmed Threads post, and record timings in the log table at the bottom.

## 1. Install `threads-instagram-mcp`

Install via `npx`, Homebrew, Docker, MCPB, or a GitHub Releases binary, then verify the binary responds:

```sh
threads-instagram-mcp --version
```

Expected: prints `threads-instagram-mcp <version> commit <sha> mcp-eras 2026-07-28,2025-11-25` and exits `0`.

## 2. Generate a 256-bit KEK

Create a `0600` Key Encryption Key file (or store a 32-byte base64 key in your OS keyring or `THREADS_INSTAGRAM_MCP_KEK`):

```sh
mkdir -p ~/.threads-instagram-mcp
head -c 32 /dev/urandom | base64 > ~/.threads-instagram-mcp/kek.key
chmod 600 ~/.threads-instagram-mcp/kek.key
```

Expected: `~/.threads-instagram-mcp/kek.key` exists with permissions `0600`.

## 3. Connect your Meta Threads account

Complete [Meta App Setup](meta-app-setup.md) and import your long-lived token via `stdin` (or connect via OAuth in `remote` mode):

```sh
printf '%s\n' 'EXAMPLE_THREADS_TOKEN' | threads-instagram-mcp accounts import \
  --platform=threads \
  --kek-file="$HOME/.threads-instagram-mcp/kek.key" \
  --token-stdin \
  --label=EXAMPLE_HANDLE
```

Expected: prints JSON with `"platform": "threads"`, `"status": "active"`, and `"missing_scopes": []`, without echoing the raw token.

## 4. Run `doctor` pre-flight check

Run the full diagnostic suite before starting your MCP client or publishing:

```sh
threads-instagram-mcp doctor --check=all --kek-file="$HOME/.threads-instagram-mcp/kek.key"
```

Expected: exits `0` with `[ok]` for `config_ok`, `kek_ok`, `store_ok`, `accounts_ok`, `tokens_grant_ok`, `quota_ok`, and `audit_chain_ok`.

## 5. Configure your MCP client

Copy the matching config from [Client Configs](clients.md) (`docs/clients/`) into your MCP client and restart or reload the client.

Expected: the client starts `threads-instagram-mcp serve --mode=local` and lists tools such as `server_diagnostics`, `threads_me`, and `threads_post`.

## 6. Run a read-only sanity check

Ask your client to call `server_diagnostics` and `threads_me` (read tools never require confirmation).

Expected: `server_diagnostics` reports healthy store/accounts, and `threads_me` returns your `@EXAMPLE_HANDLE` profile.

## 7. Preview and confirm `threads_post`

Ask your client to publish a short test post with `threads_post` (start with `dry_run: true` if you want to inspect the preview first, then run without `dry_run` and approve via your client's [confirmation channel](confirm-channels.md)).

Expected: you see a human confirmation prompt (`mrtr`, `elicitation`, `approval_link`, or opt-in `tool_code`); after approving, `threads_post` returns the published `post_id` and `permalink`.

## 8. Verify the published post and audit chain

Open the returned `permalink` in Threads (or call `threads_get_post`) and verify the local audit hash chain:

```sh
threads-instagram-mcp audit verify
```

Expected: the post is visible on Threads and `audit verify` exits `0` with `"ok": true`.

## Time Log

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
