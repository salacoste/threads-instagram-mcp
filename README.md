# threads-instagram-mcp

[![CI](https://github.com/salacoste/threads-instagram-mcp/actions/workflows/ci.yml/badge.svg)](https://github.com/salacoste/threads-instagram-mcp/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Go 1.27](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white)](go.mod)
[![MCP Registry](https://img.shields.io/badge/MCP_Registry-io.github.salacoste%2Fthreads--instagram--mcp-7c3aed)](server.json)
[![GitHub Pages](https://img.shields.io/badge/Docs-GitHub_Pages-0ea5e9?logo=githubpages&logoColor=white)](https://salacoste.github.io/threads-instagram-mcp/)

*Читать на русском: [README.ru.md](README.ru.md) · Website: [salacoste.github.io/threads-instagram-mcp](https://salacoste.github.io/threads-instagram-mcp/) ([EN](https://salacoste.github.io/threads-instagram-mcp/en/) · [RU](https://salacoste.github.io/threads-instagram-mcp/ru/) · [ES](https://salacoste.github.io/threads-instagram-mcp/es/) · [PT](https://salacoste.github.io/threads-instagram-mcp/pt/))*

`threads-instagram-mcp` is a local-first **Model Context Protocol (MCP)** server in Go for **Threads** and **Instagram** via the **Meta Graph API**. Built for **Claude**, **Cursor**, **VS Code**, **Codex**, and **ChatGPT**, it ships **55 MCP tools** across 15 toolsets, **6 MCP prompts**, and **6 MCP resources** (including `threads-instagram-mcp://platform-limits`), providing safe, human-confirmed publishing (Trial Reels, collabs, scheduling, cross-reshare), discovery, reply/comment moderation, fault-isolated parallel insights, quota tracking, opt-in Instagram Direct Messages (`ig_dm_*` and `ig_private_reply`), `appsecret_proof` signing, and tamper-evident audit verification, backed by an AES-256-GCM encrypted vault, SQLite WAL / PostgreSQL 17 storage, and fail-closed defaults.

## What It Provides

- **55 MCP tools, 6 MCP prompts, and 6 MCP resources** across Threads, Instagram, discovery, insights, media staging, accounts, ops, and opt-in Instagram DMs ([LLM Index](llms.txt) · [Agent Operator Guide](AGENTS.md))
- **Local-first stdio, local HTTP daemon, and remote HTTPS modes** ([Deployment Modes](docs/modes.md))
- **Mandatory human confirmation** for every write and destructive operation ([Confirmation Channels](docs/confirm-channels.md))
- **Envelope encryption (AES-256-GCM)** for tokens and secrets using a 256-bit Key Encryption Key (KEK) in the OS keyring, environment variable, or `0600` file
- **Tamper-evident hash-chained audit log** (`audit verify`) and per-account write circuit breakers (`breaker reset`)
- **Built-in diagnostics** (`doctor`) covering config, KEK, SQLite WAL store, accounts, 90-day grants, 2027-03-22 eligibility, media probing, quotas, and remote security ([Doctor Reference](docs/doctor.md))

## Installation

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

### MCPB Bundle (Claude Desktop)

Download `threads-instagram-mcp_<os>_<arch>.mcpb` from [GitHub Releases](https://github.com/salacoste/threads-instagram-mcp/releases) and open it in Claude Desktop.

### GitHub Releases Binary

Download the archive for your OS/architecture and `checksums.txt` from [GitHub Releases](https://github.com/salacoste/threads-instagram-mcp/releases), verify the SHA-256 checksum, extract `threads-instagram-mcp`, and place it on your `PATH`.

## Quick Start

1. Follow the [Meta App Setup Guide](docs/meta-app-setup.md) to create a Meta App or import a long-lived Threads token.
2. Create a 256-bit KEK and import your account token without putting secrets in shell arguments:

```sh
head -c 32 /dev/urandom | base64 > ~/.threads-instagram-mcp/kek.key
chmod 600 ~/.threads-instagram-mcp/kek.key
printf '%s\n' 'EXAMPLE_THREADS_TOKEN' | threads-instagram-mcp accounts import --platform=threads --kek-file="$HOME/.threads-instagram-mcp/kek.key" --token-stdin --label=EXAMPLE_HANDLE
```

3. Verify your setup with `doctor`:

```sh
threads-instagram-mcp doctor --check=all --kek-file="$HOME/.threads-instagram-mcp/kek.key"
```

4. Add the server to your MCP client using [Client Configs](docs/clients.md) and walk through the [First-Post Checklist](docs/first-post-checklist.md).

## Guides

- [Meta App Setup](docs/meta-app-setup.md) — create the Meta App, Threads Tester invite, required scopes, HTTPS redirect URI, local tunnel, and `accounts import`
- [Meta App Review & Go-Live Playbook](docs/meta-app-review.md) — Standard vs Advanced Access permission matrix across `unified`, `fb_login_page`, and `ig_login`, agency workflow, Business Verification, 7-step screencast shot list, and reviewer template
- [Instagram Direct Messages Guide](docs/guides/instagram-dms.md) — opt-in `--enable-ig-dm`, 24h DM window, 7-day `ig_private_reply` (comment-to-DM), and `HUMAN_AGENT` tag
- [Legal Templates for Go-Live](docs/legal/privacy-policy-template.md) — 5-minute self-hostable Privacy Policy and [Data Deletion Instructions](docs/legal/data-deletion-template.md)
- [First-Post Checklist](docs/first-post-checklist.md) — step-by-step verification from install to your first published post
- [Client Configs](docs/clients.md) — copy-paste configs for Claude Desktop, Claude Code, Cursor, VS Code, Codex CLI, and ChatGPT remote
- [Confirmation Channels](docs/confirm-channels.md) — `mrtr`, `elicitation`, `approval_link`, `tool_code`, `scheduled`, and `deny`
- [Doctor Reference](docs/doctor.md) — every `doctor` diagnostic code and its fix
- [Deployment Modes](docs/modes.md) — `local`, `local-daemon`, and `remote`
- [Agent Operator Guide](AGENTS.md) & [llms.txt](llms.txt) — tool safety classes, `dry_run`, untrusted content rules, and full 55-tool / 6-prompt / 6-resource index

## Security Summary

- **No plaintext token storage**: Meta tokens are encrypted with a 256-bit KEK (`OS keyring` -> `THREADS_INSTAGRAM_MCP_KEK` -> `0600` `--kek-file`) and never accepted as `--token` argv flags.
- **No silent writes**: every `write` or `destructive` tool requires human confirmation; `--readonly` disables all write and destructive tools.
- **SSRF & secret redaction**: outbound media URLs and error/log outputs are scrubbed through the secret registry; no browser automation is used.
- **Fail-closed remote & daemon guards**: `daemon` binds loopback only with `Host`/`Origin`/Bearer checks; `remote` requires `https://` `--public-url`, a configured KEK, and OAuth 2.1 + PKCE.
