# threads-instagram-mcp

[![CI](https://github.com/salacoste/threads-instagram-mcp/actions/workflows/ci.yml/badge.svg)](https://github.com/salacoste/threads-instagram-mcp/actions/workflows/ci.yml)
[![Studio QA](https://github.com/salacoste/threads-instagram-mcp/actions/workflows/studio-qa.yml/badge.svg)](https://github.com/salacoste/threads-instagram-mcp/actions/workflows/studio-qa.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Go 1.27](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white)](go.mod)
[![MCP Registry](https://img.shields.io/badge/MCP_Registry-io.github.salacoste%2Fthreads--instagram--mcp-7c3aed)](server.json)
[![Glama MCP Server](https://glama.ai/mcp/servers/salacoste/threads-instagram-mcp/badges/score.svg)](https://glama.ai/mcp/servers/salacoste/threads-instagram-mcp)
[![GitHub Pages](https://img.shields.io/badge/Docs-GitHub_Pages-0ea5e9?logo=githubpages&logoColor=white)](https://salacoste.github.io/threads-instagram-mcp/)

*Читать на русском: [README.ru.md](README.ru.md) · Website: [salacoste.github.io/threads-instagram-mcp](https://salacoste.github.io/threads-instagram-mcp/) ([EN](https://salacoste.github.io/threads-instagram-mcp/en/) · [RU](https://salacoste.github.io/threads-instagram-mcp/ru/) · [ES](https://salacoste.github.io/threads-instagram-mcp/es/) · [PT](https://salacoste.github.io/threads-instagram-mcp/pt/)) · Glama Directory: [glama.ai/mcp/servers/salacoste/threads-instagram-mcp](https://glama.ai/mcp/servers/salacoste/threads-instagram-mcp)*

<p align="center"><img src="docs/assets/hero-banner.png" alt="Threads &amp; Instagram MCP Server v1.7.2" width="100%"></p>

`threads-instagram-mcp` (`v1.7.2`) is a local-first **Model Context Protocol (MCP)** server in Go for **Threads** and **Instagram** via the **Meta Graph API**. Built for **Claude**, **Cursor**, **VS Code**, **Codex**, and **ChatGPT**, it ships **91 MCP tools** (77 catalog + 13 opt-in `ig.dm`: 5 behind `--enable-ig-dm` + 8 double-opt-in behind `--enable-ig-dm --enable-ig-autodm` + 1 opt-in `intel.byok` behind `--enable-intel-byok --intel-byok-ack`) across 19 toolsets (`27` tools on default startup), **12 MCP prompts** (6 core + 6 Wave 10–12 workflow prompts), and **9 MCP resources** (+ 2 experimental opt-in `ui://` MCP Apps preview resources via `--enable-mcp-ui`), providing safe, human-confirmed publishing (Threads Polls `poll_attachment` & GIFs `gif_attachment`, Instagram Stories `ig_list_stories` & `ig_get_story_insights`, Trial Reels, collabs, Reels `audio_configuration` & atomic `first_comment`, 3-phase scheduled container pre-creation, direct local video `rupload.facebook.com`, cross-reshare), optional `ffmpeg`/`ffprobe` media prep (`media.prep` with `--ffmpeg-hwaccel=none|auto` & 4–6 frame contact sheets), pure-Go `PNG/WebP -> JPEG` conversion & branded Latin+Cyrillic PDF Media Kits (`<config_dir>/media-kit.yaml`, local TTF override, opt-in Typst), an opt-in embedded Web Studio (`--enable-web-ui` / `studio open`, including zero-credential `--demo` mode, dark theme toggle `studio_dark.css`, Remote Agency Client Review Links, visual DM Flow Builder with 3 compliant templates & Calendar auto-bind, and CRM Lead Table), multi-step IG DM lead-capture FSM, AES-256-GCM encrypted CRM & HMAC-SHA256 signed webhook outbox (`ig.dm`), official-API competitor watchlists, oEmbed swipe-file, budget-smart Trend Radars, and official Meta Ad Library search (`intel`), neutral `/v1` BYOK external enrichment (`intel.byok`), local-first drafts & pre-publish linting, a unified cross-platform triage inbox & batch moderation, computed creator analytics, context-window profiles (`--tools`), `format: "compact"` outputs, zero-friction CLI `install` / `call`, opt-in Instagram Direct Messages (`ig_dm_*`, `ig_dm_set_profile`, `ig_private_reply`, and webhook Comment-to-DM rules), stateless HMAC DCR (`--remote-stateless-dcr`) + refresh-family replay revocation, `doctor --check=app-review` & `doctor --check=intel` (51 total doctor codes), `appsecret_proof` signing, and tamper-evident audit verification, backed by an AES-256-GCM encrypted vault, SQLite WAL / PostgreSQL 17 storage, and fail-closed defaults. You can also browse its tools, check its quality score, or test it online via the [Glama MCP Server listing](https://glama.ai/mcp/servers/salacoste/threads-instagram-mcp) and [MCP Inspector](https://glama.ai/mcp/inspector).

## What It Provides

- **91 MCP tools (77 catalog + 13 opt-in `ig.dm` + 1 opt-in `intel.byok`), 12 MCP prompts, and 9 MCP resources (+ 2 opt-in `ui://`)** across 19 toolsets ([LLM Index](llms.txt) · [Agent Operator Guide](AGENTS.md))
- **Threads Polls & GIFs + Instagram Stories (`v1.7.0`)**: `threads_post` and `threads_post_chain` support official `poll_attachment` (2–4 options, `<= 25` runes each) and `gif_attachment` (`TENOR` / `GIPHY`); `ig_list_stories` (`ig.read`) and `ig_get_story_insights` (`insights`, `views`/`reach`/`replies`/`shares`/`navigation`) add full active-24h Story read and analytics coverage
- **Zero-Credential Web Studio `--demo` & Dark Theme (`v1.7.0`, `--enable-web-ui`)**: run `threads-instagram-mcp serve --mode=daemon --enable-web-ui --demo` for an in-memory sandbox (Calendar, Approvals, Drafts, Analytics, real pure-Go PDF Media Kit, DM Flows + Simulator, and CRM Leads) with zero KEK or Meta tokens (hard-blocked in `--mode=remote`), plus a CSP-safe Dark Theme toggle (`studio_dark.css` / `localStorage` + `prefers-color-scheme`)
- **BYOK External Enrichment Contract (`/v1`, `intel.byok`, +1 opt-in tool)**: `intel_byok_enrich` (`--enable-intel-byok --intel-byok-ack --enrichment-provider-url --enrichment-provider-allow-hosts`) + `threads-instagram-mcp intel byok set-key --key-stdin|--key-env` (`vault:intel.byok.<principal>`), neutral `/v1` JSON contract (`/v1/profile/lookup`, `/v1/posts/recent`, `/v1/topic/search`), structural Meta-credential firewall, `netguard` SSRF defense, `source: "byok_enrichment"` snapshot provenance, and zero core scraping dependencies ([BYOK Enrichment Guide](docs/byok-enrichment.md))
- **Remote Agency Client Review Links & Calendar-to-Flow Auto-Binding (`v1.6.0`, Web Studio + CRM)**: expiring revocable review links in `--mode=remote --enable-web-ui` (`/api/v1/review-links`, `/studio/review/{token}`, SHA-256 `token_hash` only, `ClassDestructive` permanently forbidden, `confirm.StudioDecider` + redacted revision notes), `pending_op_id` automatic `media_id` binding + `flow.autobound` SSE on `PUBLISHED`, and 3 one-click compliant DM Flow templates (*Lead Magnet*, *Interactive Quiz*, *VIP Support*) ([Web Studio Guide](docs/web-studio.md))
- **Multi-Step IG DM Lead-Capture FSM, Encrypted CRM & Signed Webhook Outbox (`EPIC-34`, +6 double-opt-in tools in `ig.dm`)**: `ig_dm_flow_set`, `ig_dm_flow_list`, `ig_dm_flow_simulate`, `ig_dm_flow_delete`, `crm_leads_list`, and `crm_lead_delete` (`--enable-ig-dm --enable-ig-autodm`), `7` DAG node primitives, strict 24h window + structural compile-time ban on bot `HUMAN_AGENT`, shared Private Reply claim ledger, AES-256-GCM PII + atomic GDPR erasure, formula-safe CSV export, HMAC-SHA256 signed webhook outbox with `netguard` SSRF defense, `n8n`/`make`/`hubspot`/`google_sheets` presets, and Web Studio `Flows` & `Leads` tabs ([DM Flows & CRM Guide](docs/dm-flows-crm.md))
- **Budget-Smart Trend Radars, Official Meta Ad Library & `intel` Quota Governance (`EPIC-35`, +4 tools in `intel`)**: `intel_trend_radar_manage`, `intel_trend_radar` (5-slot IG hashtag reserve floor + 70% Threads cap + 30d stale item pruning), `meta_ad_library_search` (`ads_archive`, EU/UK DSA metrics, `days_active`, `access_token` stripping, `threads-instagram-mcp intel ad-library set-token`), `intel_quota_status`, and `doctor --check=intel` (`6` additive `intel_*` codes) ([Trend Radar & Ad Library Guide](docs/trend-radar-ad-library.md))
- **Media Preparation, `PNG/WebP -> JPEG` & Branded PDF Media Kit (`media.prep` + Phase 2)**: optional `ffmpeg`/`ffprobe` discovery (`--ffmpeg-path`, `--ffprobe-path`, `--ffmpeg-hwaccel=none|auto` with Apple Silicon `h264_videotoolbox` / NVIDIA `h264_nvenc` and automatic `libx264` fallback), `media_prepare_video`, `media_extract_cover` (including 4–6 frame `contact_sheet_count`), pure-Go `media_stage(convert_to_jpeg=true)`, `<config_dir>/media-kit.yaml` persisted brand defaults, local `brand.font_override_path` (`<= 12 MiB`), and pure-Go `fpdf` or opt-in `--pdf-renderer=typst` (`--typst-path`, `--root <jobDir>` JSON confinement) ([Media Prep & PDF Guide](docs/media-prep-pdf.md))
- **Opt-In Embedded Web Studio (`EPIC-32`, `--enable-web-ui`)**: zero-CDN SPA launched via `threads-instagram-mcp studio open` (`daemon` or `remote` mode only), drag-and-drop calendar, R5-safe Visual Approval Inbox (`StudioDecider`, Bearer self-approval blocked), Drafts Studio, Visual DAG Flow Builder (`Flows`), CRM Lead Table + Outbox DLQ (`Leads`), analytics with 1-click PDF download, and live SSE ([Web Studio Guide](docs/web-studio.md))
- **Official-API Competitor Intel & oEmbed Swipe-File (`EPIC-33`, `intel`)**: 10 `read`/`local` tools total (`intel_watchlist_*`, `intel_oembed_lookup`, `intel_inspiration_*`, `intel_trend_radar*`, `meta_ad_library_search`, `intel_quota_status`), non-starvation `QuotaGuard`, longitudinal benchmarks, R3-clean Meta oEmbed swipe-file bridged to `draft_save(source_inspiration_id=...)`, `threads-instagram-mcp://inspirations`, 30d/90d retention pruning, and permanent `R7` zero-scraper guarantee ([Competitor Intel Guide](docs/competitor-intel.md))
- **IG Business DM Automation & Comment-to-DM Rules (`EPIC-30`)**: `ig_dm_set_profile` (Ice Breakers `<= 4`, Persistent Menu `<= 3`), rich `ig_dm_send` (`quick_replies`, `reply_to_mid`, `reaction`, SSRF-guarded `media_attachment`), and double-opt-in webhook Comment-to-DM rule engine (`--enable-ig-dm --enable-ig-autodm`, `ig_autodm_rule_set`, `ig_autodm_rule_list`, anti-replay/per-user dedup, template rotation, `>= 5s` pacing)
- **Reels Audio & Atomic First-Comment Chaining (`EPIC-30`)**: `ig_search_audio` (`music` / `original_sound`), `audio_configuration` volume mixing, and atomic `first_comment` chaining in `ig_publish` with partial-success transparency (`first_comment_id` / `first_comment_error`)
- **Remote OAuth 2.1 Hardening, App-Review Doctor & MCP UI (`EPIC-30`)**: atomic refresh-token family replay revocation, `--remote-stateless-dcr` stateless HMAC Dynamic Client Registration, `doctor --check=app-review` (4 additive codes: `app_review_ok`, `app_review_scope_missing`, `app_review_dm_pending`, `app_review_discovery_pending`), and experimental opt-in CSP-locked `ui://` MCP Apps read-only preview resources (`--enable-mcp-ui`)
- **Local-first Drafts & Idea Bank (`EPIC-26`)**: `draft_save` (with deterministic pre-publish linter and bigram Jaccard similarity check), `draft_list`, `draft_delete`, `draft_promote`, and `threads-instagram-mcp://drafts`
- **Unified Triage Inbox & Batch Moderation (`EPIC-27`)**: `inbox_list` (merging persisted webhooks with live IG comments and tags), `inbox_mark_handled`, `ig_batch_comment_actions` (1–50 ops with dynamic destructive escalation on `delete`), and `threads_batch_reply_actions`
- **Computed Creator Analytics & Media Kit (`EPIC-28`)**: `analytics_snapshot` (plus optional `--analytics-snapshot-interval-hours`), `analytics_growth_report`, `analytics_best_time`, and `analytics_media_kit`
- **Context-Window Economics & Publishing Pipeline (`EPIC-29`)**: `--tools=<threads|instagram|read|creator|all>` schema profiles, `format: "compact"` list output (~68.5% smaller while preserving `<untrusted-content>` escaping), zero-friction CLI `install <client>` & `call <tool>`, global `--dry-run`, `policy.disabled_actions` (`--disabled-actions`), 3-phase scheduled IG container pre-creation (`--precreate-lead-minutes`), and direct local video byte upload via `rupload.facebook.com`
- **Local-first stdio, local HTTP daemon, and remote HTTPS modes** ([Deployment Modes](docs/modes.md))
- **Mandatory human confirmation** for every write and destructive operation ([Confirmation Channels](docs/confirm-channels.md))
- **Envelope encryption (AES-256-GCM)** for tokens and secrets using a 256-bit Key Encryption Key (KEK) in the OS keyring, environment variable, or `0600` file
- **Tamper-evident hash-chained audit log** (`audit verify`) and per-account write circuit breakers (`breaker reset`)
- **Built-in diagnostics** (`doctor`): covering config, KEK, SQLite WAL store, accounts, 90-day grants, 2027-03-22 eligibility, media & `ffmpeg` probing, quotas, remote security, `app-review`, and `intel` readiness (51 checks, [Doctor Reference](docs/doctor.md))

## Context-Window Token Benchmark

<p align="center"><img src="site/assets/img/context-economics.png" alt="Context-Window Token Benchmark" width="100%"></p>

Scope exposed tool schemas with `--tools=<profile>`, switch list tools to `format: "compact"` (reducing a 25-post list payload from `14,192` JSON bytes to `4,470` bytes — **68.50% smaller** while keeping `<untrusted-content>` framing intact), or invoke single tools from the terminal via `threads-instagram-mcp call <tool>` with **0 idle MCP context tokens** (measured with `go test -v ./internal/mcpserver -run TestToolsProfileSchemaCounts`):

| Mode / `--tools` Profile | Tools Exposed | Schema Bytes | Est. Idle MCP Tokens | Notes |
|---|---:|---:|---:|---|
| `threads-instagram-mcp call <tool>` | 0 (CLI) | 0 | **0** | Direct CLI runner; interactive TTY gate for writes |
| `default` (omitted `--tools` / `--toolsets`) | 27 | 48,284 | ~12,071 | `threads.read,threads.write,media,accounts,ops` (unchanged) |
| `--tools=instagram` | 34 | 45,907 | ~11,476 | Instagram read (incl. `ig_list_stories`, `ig_search_audio`), write, moderation, delete, insights, ops |
| `--tools=threads` | 33 | 57,330 | ~14,332 | Threads read, write (`poll_attachment`/`gif_attachment`), moderation, delete, media, accounts, ops |
| `--tools=instagram --enable-ig-dm` | 39 | 53,319 | ~13,329 | Instagram + 5 `ig.dm` tools (+8 `ig_autodm_*`/`ig_dm_flow_*`/`crm_*` with `--enable-ig-autodm` = 47) |
| `--tools=read` | 54 | 87,700 | ~21,925 | Read-only across Threads, IG (incl. `ig_list_stories`, `ig_search_audio`), insights (`ig_get_story_insights`), drafts, intel, ops, audit |
| `--tools=creator` | 65 | 110,193 | ~27,548 | Daily creator workflow: Threads + IG (incl. Stories) + drafts + insights + `media.prep` + `intel` + ops |
| `--tools=all` | 77 | 126,261 | ~31,565 | Full catalog excluding opt-in `ig.dm` and `intel.byok` |
| `--tools=all --enable-ig-dm` | 82 | 133,673 | ~33,418 | Catalog + 5 `ig.dm` tools (add `--enable-ig-autodm` for 90; add `intel.byok` flags for all **91** tools) |
| `format: "compact"` (list payloads) | — | **-68.50%** | **~68.5% smaller** | Tab-delimited output with `<untrusted-content>` escaping |

## Installation

### npx (Node.js >= 18)

```sh
npx -y threads-instagram-mcp serve --mode=local
```

### Docker

```sh
docker run -i ghcr.io/salacoste/threads-instagram-mcp:1.7.2 serve --mode=local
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

## MCP Prompts (12)

- **Core publishing & triage prompts (6)**: `draft-thread`, `triage-inbox`, `what-worked`, `repurpose-threads-to-ig`, `analytics-report`, `trial-reel-ideation`
- **Wave 10–12 workflow prompts (6)**: `competitor_benchmark_audit`, `dm_lead_funnel_blueprint`, `ad_library_creative_teardown`, `sponsor_media_kit_pitch`, `reels_cover_and_hook_review`, `agency_client_approval_batch`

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
- [Media Preparation & PDF Media Kit](docs/media-prep-pdf.md) — optional `ffmpeg`/`ffprobe` (`media.prep`, `--ffmpeg-hwaccel=none|auto`, 4–6 frame contact sheets), `media_prepare_video`, `media_extract_cover`, pure-Go `PNG/WebP -> JPEG`, `<config_dir>/media-kit.yaml`, `brand.font_override_path`, and opt-in Typst (`--pdf-renderer=typst`, `--typst-path`)
- [Embedded Web Studio (`--enable-web-ui`)](docs/web-studio.md) — `studio open` loopback bootstrap, zero-credential `--demo` mode, Dark Theme (`studio_dark.css`), Remote Agency Client Review Links (`/api/v1/review-links`, `/studio/review/{token}`), drag-and-drop calendar, R5-safe Visual Approval Inbox (`StudioDecider`), Drafts Studio, Visual Flow Builder (`Flows`) + 3 templates + Calendar auto-bind (`pending_op_id`), CRM Lead Table + Outbox DLQ (`Leads`), 1-click PDF download, live SSE, and strict CSP
- [Multi-Step IG DM Flows, CRM & Signed Webhook Outbox](docs/dm-flows-crm.md) — double-opt-in `6` tools in `ig.dm`, 7 DAG node primitives, Calendar-to-Flow auto-binding (`pending_op_id` -> `media_id` + `flow.autobound` SSE), 3 turnkey compliant templates, strict 24h window + structural ban on bot `HUMAN_AGENT`, shared Private Reply dedup ledger, AES-256-GCM PII + atomic GDPR erasure, formula-safe CSV, HMAC-SHA256 webhook outbox (`netguard` SSRF defense + `n8n`/`make`/`hubspot`/`google_sheets` presets)
- [Competitor Intel & Swipe-File (`intel`)](docs/competitor-intel.md) — official-API watchlists, non-starvation `QuotaGuard`, R3-clean Meta oEmbed swipe-file -> `draft_save(source_inspiration_id=...)`, 30d/90d retention pruning, and permanent `R7` zero-scraper guarantee
- [Trend Radars, Official Meta Ad Library & `intel` Quotas](docs/trend-radar-ad-library.md) — budget-smart `intel_trend_radar*` (5-slot IG hashtag reserve floor + 70% Threads cap + 30d pruning), `meta_ad_library_search` (`ads_archive`, EU/UK DSA metrics, `days_active`, `access_token` stripping, `intel ad-library set-token`), `intel_quota_status`, and `doctor --check=intel`
- [BYOK External Enrichment Contract (`/v1`)](docs/byok-enrichment.md) — opt-in `intel_byok_enrich` (`intel.byok`, `--enable-intel-byok --intel-byok-ack`), `intel byok set-key`, neutral `/v1` JSON contract + OpenAPI 3.1 spec, structural Meta-credential firewall, `netguard` SSRF defense, and companion architecture
- [Agent Operator Guide](AGENTS.md) & [llms.txt](llms.txt) — tool safety classes, `dry_run`, untrusted content rules, and full 91-tool / 12-prompt / 9-resource (+ 2 `ui://`) index

## Security Summary

- **No plaintext token storage**: Meta tokens are encrypted with a 256-bit KEK (`OS keyring` -> `THREADS_INSTAGRAM_MCP_KEK` -> `0600` `--kek-file`) and never accepted as `--token` argv flags.
- **No silent writes**: every `write` or `destructive` tool requires human confirmation; `--readonly` disables all write and destructive tools, global `--dry-run` forces pre-flight validation, and `policy.disabled_actions` (`--disabled-actions`) blocks named tools completely.
- **SSRF & secret redaction**: outbound media URLs and error/log outputs are scrubbed through the secret registry; no browser automation is used.
- **Fail-closed remote & daemon guards**: `daemon` binds loopback only with `Host`/`Origin`/Bearer checks; `remote` requires `https://` `--public-url`, a configured KEK, and OAuth 2.1 + PKCE.
