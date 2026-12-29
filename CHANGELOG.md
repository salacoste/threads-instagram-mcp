# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [1.0.3] - 2026-12-29

### Fixed
- **MCP Registry Manifest (`server.json`)**: Removed the disallowed `version` field from the OCI package entry (keeping the tag embedded in `identifier: ghcr.io/salacoste/threads-instagram-mcp:1.0.3`) to satisfy live MCP Registry validation, and aligned `spec/dist` schema tests accordingly.

## [1.0.2] - 2026-12-29

### Fixed
- **Release Workflow (`.github/workflows/release.yml`)**: Split `npm-publish` into a dedicated `needs: [release]` job (ahead of `registry-publish`) for independent rerun safety, and normalized `npm/package.json` `repository.url` to `git+https://...`.

## [1.0.1] - 2026-12-29

### Fixed
- **PostgreSQL Quota Serialization (`internal/quota`)**: Serialize `quota.Ledger.Reserve` writes via `store.DB.SerializeWrite` to prevent `READ COMMITTED` races under concurrent reservations on PostgreSQL 17.
- **Release Pipeline (`.github/workflows/release.yml`)**: Switched npm wrapper publishing to tokenless OIDC Trusted Publishing (`--provenance --access public`) and installed `mcp-publisher` via `go install github.com/modelcontextprotocol/registry/cmd/publisher@latest`.

### Changed
- **GitHub Pages (`site/`)**: Redesigned all 4 localized sites (`EN`, `RU`, `ES`, `PT`) with a self-contained light-first design token system + real dark theme, interactive 4-step approval/FSM walkthrough, filterable 43-tool catalog, and complete 6-channel confirmation matrix.

## [1.0.0] - 2026-12-28

Initial open-source release of **Threads & Instagram MCP Server** (`io.github.salacoste/threads-instagram-mcp`).

### Added

#### Threads (Phase 1 — Default Toolsets)
- **Account & Token Lifecycle**: Meta Threads OAuth connect flow, manual stdin token import (`accounts import` / `accounts import-token`), automatic token refresh, 90-day grant expiry warnings, and 2027-03-22 public 18+ eligibility diagnostics.
- **Publishing & Content**: Text, image, video, carousel, quote, repost, sequential post chains, polls, GIF attachments, spoiler ranges, long-form styled text attachments, and scheduled publishing (`schedule_at`) via a durable lease-based job scheduler.
- **Engagement, Moderation & Analytics**: Replies, conversation threads, mentions, pending reply review (`approve`/`ignore`), hide/unhide replies, destructive post deletion (human-only confirmation), keyword search, post/profile insights, and publishing quota inspection (`threads_get_quota` + `threads-instagram-mcp://quota/{account}`).
- **Webhooks & Real-Time Inbox**: HMAC-SHA256 verified webhook ingestion (`/webhooks/threads`), replay/delivery deduplication, async event processing, 30-day retention, `inbox_list`, and `threads-instagram-mcp://inbox` resource update notifications.

#### Instagram (Phase 2 & 3 — Opt-In Toolsets)
- **Multi-Profile Authentication (`ig.read`, `ig.write`)**: Support for `unified` (SUAT), `fb_login_page` (Facebook Login + Page-linked IG), and `ig_login` (legacy Instagram Login) with strict host isolation (`graph.facebook.com` vs `graph.instagram.com`) and per-profile tool availability reporting in `server_diagnostics`.
- **Instagram Publishing & Quotas**: `ig_me`, `ig_list_media`, dynamic `content_publishing_limit` quota snapshots (`ig_get_quota`, bucket `ig_posts`, zero hardcoded limits), and `ig_publish` supporting JPEG images, carousels (up to 20 mixed image/video items), videos (mapped to Reels with `share_to_feed=true`), Reels (with optional cover), and Stories with pre-upload validation and 15-minute video polling budgets.
- **Comments, Moderation & Insights (`ig.moderation`, `ig.delete`, `ig.insights`)**: `ig_list_comments`, `ig_reply_comment`, `ig_hide_comment`, human-only destructive `ig_delete_comment`, and `ig_get_insights` with retired-metric guards.
- **Policy-Gated Direct Messages (`--enable-ig-dm`, `ig.dm`)**: Off by default; includes `ig_dm_list_threads`, `ig_dm_get_thread`, inbound `/webhooks/instagram` `messaging[]` inbox ingestion (with `mid` dedupe and flag-off text stripping), and `ig_dm_send` with double-checked 24-hour standard and 7-day `HUMAN_AGENT` messaging windows, `policy_violation` error mapping, and 2 sends/s per-account rate limiting.

#### Security, Reliability & Operations
- **Human-in-the-Loop Confirmation**: Sealed `confirm.Approval` tokens enforced across MRTR (`2026-07-28`), MCP Elicitation (`2025-11-25`), remote `/approve/{token}` web links (CSP/CSRF/one-time-use), and opt-in `tool_code` (strictly forbidden for destructive operations).
- **Duplicate-Free Publishing FSM**: Persists `PUBLISHING` before every external write and resolves ambiguous failures (`DropAfterCommit`, timeouts, crashes) through `OUTCOME_UNKNOWN` reconcilers.
- **Encrypted Vault & Tamper-Evident Audit Log**: AES-256-GCM envelope encryption (DEK + KEK rotation via `keys rotate`), secret redaction across logs/errors/outputs, SSRF network guard for remote media URLs, and append-only hash-chained audit logs (`audit verify`).
- **Dual-Era MCP Transport & Remote OAuth 2.1**: Single endpoint supporting both `2026-07-28` (stateless) and `2025-11-25` (stateful) MCP eras across `local` (stdio), `daemon` (loopback HTTP with bearer token + Origin/Host guards), and `remote` (OAuth 2.1 AS/RS, PKCE, CIMD/DCR, JWKS external IdP, Prometheus `/metrics`).
- **Storage & Multi-Instance Safety**: Zero-config SQLite (WAL) and PostgreSQL 17 (`--db postgres://...`) with atomic `FOR UPDATE SKIP LOCKED` job leases (`ErrLeaseLost` stale-owner fencing).
- **Diagnostics & Documentation**: Built-in `doctor` command with 39 frozen diagnostic codes, full EN & RU onboarding guides + copy-paste client configs (Claude Desktop, Claude Code, Cursor, VS Code, Codex CLI, ChatGPT Remote), and a 4-language GitHub Pages site (`EN`, `RU`, `ES`, `PT`).

#### Distribution & Supply Chain
- Static `CGO_ENABLED=0` binaries across 6 targets (`linux`/`darwin`/`windows` × `amd64`/`arm64`, ~22 MiB, ~6.7 ms cold start).
- GoReleaser archives + SHA-256 checksums, SPDX SBOMs, keyless Cosign signatures, GitHub build provenance attestations, distroless OCI image (`ghcr.io/salacoste/threads-instagram-mcp`), npm wrapper (`threads-instagram-mcp`), Homebrew cask, MCPB bundle, and MCP Registry `server.json`.

### Notes
- **MCP Tasks (`EPIC-19`)**: Deferred pending upstream `modelcontextprotocol/go-sdk#626` (`docs/spikes/S-tasks-go-sdk.md`). Operations remain accessible via `op_id`, `operation_get`, and `threads-instagram-mcp://operations/{id}`.

[Unreleased]: https://github.com/salacoste/threads-instagram-mcp/compare/v1.0.3...HEAD
[1.0.3]: https://github.com/salacoste/threads-instagram-mcp/compare/v1.0.2...v1.0.3
[1.0.2]: https://github.com/salacoste/threads-instagram-mcp/compare/v1.0.1...v1.0.2
[1.0.1]: https://github.com/salacoste/threads-instagram-mcp/compare/v1.0.0...v1.0.1
[1.0.0]: https://github.com/salacoste/threads-instagram-mcp/releases/tag/v1.0.0
