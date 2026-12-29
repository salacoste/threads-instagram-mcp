# threads-instagram-mcp

[![CI](https://github.com/salacoste/threads-instagram-mcp/actions/workflows/ci.yml/badge.svg)](https://github.com/salacoste/threads-instagram-mcp/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Go 1.27](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white)](go.mod)
[![MCP Registry](https://img.shields.io/badge/MCP_Registry-io.github.salacoste%2Fthreads--instagram--mcp-7c3aed)](server.json)
[![GitHub Pages](https://img.shields.io/badge/Docs-GitHub_Pages-0ea5e9?logo=githubpages&logoColor=white)](https://salacoste.github.io/threads-instagram-mcp/)

*Читать на русском: [README.ru.md](README.ru.md) · Website: [salacoste.github.io/threads-instagram-mcp](https://salacoste.github.io/threads-instagram-mcp/) ([EN](https://salacoste.github.io/threads-instagram-mcp/en/) · [RU](https://salacoste.github.io/threads-instagram-mcp/ru/) · [ES](https://salacoste.github.io/threads-instagram-mcp/es/) · [PT](https://salacoste.github.io/threads-instagram-mcp/pt/))*

`threads-instagram-mcp` (`v1.2.0`) is a local-first **Model Context Protocol (MCP)** server in Go for **Threads** and **Instagram** via the **Meta Graph API**. Built for **Claude**, **Cursor**, **VS Code**, **Codex**, and **ChatGPT**, it ships **66 MCP tools** (62 catalog + 4 opt-in `ig.dm`) across 16 toolsets, **6 MCP prompts**, and **7 MCP resources** (including `threads-instagram-mcp://platform-limits` and `threads-instagram-mcp://drafts`), providing safe, human-confirmed publishing (Trial Reels, collabs, 3-phase scheduled container pre-creation, direct local video `rupload.facebook.com`, cross-reshare), local-first drafts & pre-publish linting, a unified cross-platform triage inbox & batch moderation, computed creator analytics & media kits, context-window profiles (`--tools`), `format: "compact"` outputs, zero-friction CLI `install` / `call`, opt-in Instagram Direct Messages (`ig_dm_*` and `ig_private_reply`), `appsecret_proof` signing, and tamper-evident audit verification, backed by an AES-256-GCM encrypted vault, SQLite WAL / PostgreSQL 17 storage, and fail-closed defaults.

## What It Provides

- **66 MCP tools (62 catalog + 4 opt-in `ig.dm`), 6 MCP prompts, and 7 MCP resources** across 16 toolsets ([LLM Index](llms.txt) · [Agent Operator Guide](AGENTS.md))
- **Local-first Drafts & Idea Bank (`EPIC-26`)**: `draft_save` (with deterministic pre-publish linter and bigram Jaccard similarity check), `draft_list`, `draft_delete`, `draft_promote`, and `threads-instagram-mcp://drafts`
- **Unified Triage Inbox & Batch Moderation (`EPIC-27`)**: `inbox_list` (merging persisted webhooks with live IG comments and tags), `inbox_mark_handled`, `ig_batch_comment_actions` (1–50 ops with dynamic destructive escalation on `delete`), and `threads_batch_reply_actions`
- **Computed Creator Analytics & Media Kit (`EPIC-28`)**: `analytics_snapshot` (plus optional `--analytics-snapshot-interval-hours`), `analytics_growth_report`, `analytics_best_time`, and `analytics_media_kit`
- **Context-Window Economics & Publishing Pipeline (`EPIC-29`)**: `--tools=<threads|instagram|read|creator|all>` schema profiles, `format: "compact"` list output (~68.5% smaller while preserving `<untrusted-content>` escaping), zero-friction CLI `install <client>` & `call <tool>`, global `--dry-run`, `policy.disabled_actions` (`--disabled-actions`), 3-phase scheduled IG container pre-creation (`--precreate-lead-minutes`), and direct local video byte upload via `rupload.facebook.com`
- **Local-first stdio, local HTTP daemon, and remote HTTPS modes** ([Deployment Modes](docs/modes.md))
- **Mandatory human confirmation** for every write and destructive operation ([Confirmation Channels](docs/confirm-channels.md))
- **Envelope encryption (AES-256-GCM)** for tokens and secrets using a 256-bit Key Encryption Key (KEK) in the OS keyring, environment variable, or `0600` file
- **Tamper-evident hash-chained audit log** (`audit verify`) and per-account write circuit breakers (`breaker reset`)
- **Built-in diagnostics** (`doctor`) covering config, KEK, SQLite WAL store, accounts, 90-day grants, 2027-03-22 eligibility, media probing, quotas, and remote security ([Doctor Reference](docs/doctor.md))

## Context-Window Token Benchmark

Scope exposed tool schemas with `--tools=<profile>`, switch list tools to `format: "compact"` (reducing a 25-post list payload from `14,192` JSON bytes to `4,470` bytes — **68.50% smaller** while keeping `<untrusted-content>` framing intact), or invoke single tools from the terminal via `threads-instagram-mcp call <tool>` with **0 idle MCP context tokens** (measured with `go test -v ./internal/mcpserver -run TestToolsProfileSchemaCounts`):

| Mode / `--tools` Profile | Tools Exposed | Schema Bytes | Est. Idle MCP Tokens | Notes |
|---|---:|---:|---:|---|
| `threads-instagram-mcp call <tool>` | 0 (CLI) | 0 | **0** | Direct CLI runner; interactive TTY gate for writes |
| `default` (omitted `--tools` / `--toolsets`) | 27 | 47,353 | ~11,838 | `threads.read,threads.write,media,accounts,ops` |
| `--tools=instagram` | 32 | 42,237 | ~10,559 | Instagram read, write, moderation, delete, insights, ops |
| `--tools=threads` | 33 | 56,399 | ~14,099 | Threads read, write, moderation, delete, media, accounts, ops |
| `--tools=instagram --enable-ig-dm` | 36 | 47,369 | ~11,842 | Instagram + opt-in `ig.dm` (4 DM tools) |
| `--tools=read` | 41 | 66,479 | ~16,619 | Read-only across Threads, IG, insights, drafts, ops, audit |
| `--tools=creator` | 50 | 85,198 | ~21,299 | Daily creator workflow: Threads + IG + drafts + insights + ops |
| `--tools=all` | 62 | 101,266 | ~25,316 | Full catalog excluding opt-in `ig.dm` |
| `--tools=all --enable-ig-dm` | 66 | 106,398 | ~26,599 | Complete 66-tool surface across all 16 toolsets |
| `format: "compact"` (list payloads) | — | **-68.50%** | **~68.5% smaller** | Tab-delimited output with `<untrusted-content>` escaping |

## Installation

### npx (Node.js >= 18)

```sh
npx -y threads-instagram-mcp serve --mode=local
```

### Docker

```sh
docker run -i ghcr.io/salacoste/threads-instagram-mcp:1.2.0 serve --mode=local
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

4. Configure your client automatically with `install` (or copy from [Client Configs](docs/clients.md)), run single tools via `call`, or start with a focused `--tools` profile, then walk through the [First-Post Checklist](docs/first-post-checklist.md):

```sh
threads-instagram-mcp install cursor --dry-run
threads-instagram-mcp call server_diagnostics --json
threads-instagram-mcp serve --mode=local --tools=creator --dry-run
```

## Guides

- [Meta App Setup](docs/meta-app-setup.md) — create the Meta App, Threads Tester invite, required scopes, HTTPS redirect URI, local tunnel, and `accounts import`
- [Meta App Review & Go-Live Playbook](docs/meta-app-review.md) — Standard vs Advanced Access permission matrix across `unified`, `fb_login_page`, and `ig_login`, agency workflow, Business Verification, 7-step screencast shot list, and reviewer template
- [Instagram Direct Messages Guide](docs/guides/instagram-dms.md) — opt-in `--enable-ig-dm`, 24h DM window, 7-day `ig_private_reply` (comment-to-DM), and `HUMAN_AGENT` tag
- [Legal Templates for Go-Live](docs/legal/privacy-policy-template.md) — 5-minute self-hostable Privacy Policy and [Data Deletion Instructions](docs/legal/data-deletion-template.md)
- [First-Post Checklist](docs/first-post-checklist.md) — step-by-step verification from install to your first published post
- [Client Configs](docs/clients.md) — copy-paste configs & `install` / `call` CLI workflows for Claude Desktop, Claude Code, Cursor, VS Code, Codex CLI, and ChatGPT remote
- [Confirmation Channels](docs/confirm-channels.md) — `mrtr`, `elicitation`, `approval_link`, `tool_code`, `scheduled`, and `deny`
- [Doctor Reference](docs/doctor.md) — every `doctor` diagnostic code and its fix
- [Deployment Modes](docs/modes.md) — `local`, `local-daemon`, and `remote`
- [Agent Operator Guide](AGENTS.md) & [llms.txt](llms.txt) — tool safety classes, `dry_run`, untrusted content rules, and full 66-tool / 6-prompt / 7-resource index

## Security Summary

- **No plaintext token storage**: Meta tokens are encrypted with a 256-bit KEK (`OS keyring` -> `THREADS_INSTAGRAM_MCP_KEK` -> `0600` `--kek-file`) and never accepted as `--token` argv flags.
- **No silent writes**: every `write` or `destructive` tool requires human confirmation; `--readonly` disables all write and destructive tools, global `--dry-run` forces pre-flight validation, and `policy.disabled_actions` (`--disabled-actions`) blocks named tools completely.
- **SSRF & secret redaction**: outbound media URLs and error/log outputs are scrubbed through the secret registry; no browser automation is used.
- **Fail-closed remote & daemon guards**: `daemon` binds loopback only with `Host`/`Origin`/Bearer checks; `remote` requires `https://` `--public-url`, a configured KEK, and OAuth 2.1 + PKCE.
