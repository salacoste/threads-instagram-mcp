# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [1.7.0] - 2026-12-30

### Added

#### Threads Polls & GIFs + Instagram Stories & Story Insights (+2 tools -> 91 total)
- **Threads Polls & GIFs (`threads_post`, `threads_post_chain`)**: Added official `poll_attachment` (2–4 options, `<= 25` UTF-8 runes each, mutually exclusive with `gif_attachment`) and `gif_attachment` (`gif_id` + `provider` normalized to `TENOR` or `GIPHY`) with strict `reply_control` allowlist validation across `internal/meta/threads`, `internal/tools`, and `internal/publish`.
- **Instagram Stories (`ig_list_stories`, `ig_get_story_insights`)**: Added `ig_list_stories` (`ig.read`, `ClassRead`) for listing active (24h) Instagram Stories with opaque cursor pagination and `<untrusted-content>` caption framing, and `ig_get_story_insights` (`insights`, `ClassRead`) for querying Story metrics (`views`, `reach`, `replies`, `shares`, `navigation`) while rejecting retired `impressions`/`plays` metrics with migration hints across `unified`, `fb_login_page`, and `ig_login` profiles.

#### 6 New Wave 10–12 Workflow MCP Prompts (12 Prompts Total)
- **Workflow Prompt Suite (`internal/mcpserver/prompts_v2.go`)**: Added `competitor_benchmark_audit`, `dm_lead_funnel_blueprint`, `ad_library_creative_teardown`, `sponsor_media_kit_pitch`, `reels_cover_and_hook_review`, and `agency_client_approval_batch` alongside the original 6 core prompts (`12` total MCP prompts).

#### Zero-Credential Web Studio `--demo` Mode & Dark Theme (`--enable-web-ui`)
- **Zero-Credential Demo Mode (`--mode=daemon --enable-web-ui --demo`)**: Boots an ephemeral in-memory SQLite Web Studio sandbox seeded with 2 demo accounts, 3 pending `PREPARED` approvals, 4 drafts (`6+` calendar items), 30-day analytics + baseline, real pure-Go PDF Media Kit rendering, DM Flows + 0-call Simulator (`crm_flows: true`), and CRM Leads (`features.demo_mode: true`) with zero KEK or Meta tokens and zero Meta API calls. Hard-blocked in `--mode=remote` (`policy_violation`), while preserving Cookie + CSRF and Bearer 403 invariants.
- **Dark Theme Toggle (`studio_dark.css` + `theme.mjs`)**: Added zero-CDN `< 4 KB` dark theme overrides (`studio_dark.css`) and a CSP-safe Preact toggle (`ThemeToggleButton`) persisting `timcp_studio_theme` in `localStorage` with `prefers-color-scheme: dark` fallback.

## [1.6.1] - 2026-12-30

### Added & Changed
- **Studio-Grade PNG Visual Suite (`site/` & `README*.md`)**: Replaced SVG social previews with real PNG `og:image` / `twitter:image` (`1200×630` `og-card.png` + `og:image:type`), added `README.md` / `README.ru.md` hero banner (`docs/assets/hero-banner.png`), wired 4 localized editorial diagrams (`creator-os-showcase.png`, `safety-fsm-architecture.png`, `context-economics.png`, `deployment-modes.png`) across EN/RU/ES/PT GitHub Pages, and published `icon-512.png` + `1024×1024` Meta App icon.
- **Meta App Review Live Legal Pages (`site/legal/`)**: Published hosted Privacy Policy (`/legal/privacy/`) and Data Deletion Instructions (`/legal/data-deletion/`) on GitHub Pages.
- **MCP Directory Discovery Configs**: Added `glama.json` and `smithery.yaml` registry discovery manifests.
- **macOS Apple Silicon Homebrew Cask Quarantine Fix**: Added `xattr -dr com.apple.quarantine` post-install hook in `.goreleaser.yaml` for unsigned macOS cask binaries.

## [1.6.0] - 2026-12-29

### Added

#### Neutral `/v1` BYOK External Enrichment Contract (`intel.byok`, +1 opt-in tool)
- **Double-Opt-In BYOK Adapter (`intel_byok_enrich`)**: Added `intel_byok_enrich` (`ClassRead`) behind `--enable-intel-byok`, `--intel-byok-ack`, `--enrichment-provider-url`, and `--enrichment-provider-allow-hosts` (plus `--enrichment-provider-allow-loopback` for local/daemon sidecars, hard-blocked in `--mode=remote`).
- **Structural Meta-Credential Firewall & `netguard` SSRF Defense**: `internal/intel/byok_http.go` accepts only a narrow `BYOKKeyProvider` backed by `vault:intel.byok.<principal>` (sealed via `threads-instagram-mcp intel byok set-key --key-stdin|--key-env`), blocks redirects (`MaxRedirects: 0`), enforces `15s` timeout / `2 MiB` body cap / RFC 1918 & metadata IP blocking, strips HTML tags, wraps untrusted fields (`source: "byok_enrichment"`), and tags saved `competitor_snapshots` with `"source": "byok_enrichment"`.
- **Neutral `/v1` JSON Contract & OpenAPI 3.1 Spec**: Documented `POST /v1/profile/lookup`, `POST /v1/posts/recent`, and `POST /v1/topic/search` plus companion deployment topologies in `docs/byok-enrichment.md` and `docs/byok-enrichment.ru.md`, keeping core `threads-instagram-mcp` free of scraping and third-party vendor SDKs (`R7`).

#### Remote Agency Client Review Links, Calendar-to-Flow Auto-Binding & 3 Compliant Flow Templates
- **Remote Agency Client Review Links (`--mode=remote --enable-web-ui`)**: Added `POST /api/v1/review-links`, `GET /api/v1/review-links`, `DELETE /api/v1/review-links/{id}`, `GET /studio/review/{token}`, `GET /api/v1/review/{token}`, and `POST /studio/review/{token}/decision` (all routes fail closed with `404` in `daemon` mode). Stores only SHA-256 `token_hash` in `studio_review_links`, permanently forbids `ClassDestructive` operations, routes client approvals through `confirm.StudioDecider` (`ChannelWebStudio`), and records `obs.RedactJSON`-scrubbed client revision notes in `operation_events`.
- **Calendar-to-Flow Auto-Binding (`pending_op_id` -> `media_id`)**: Attached pre-confirmed DM flows to scheduled Instagram posts via `pending_op_id`. When `publish.ScheduledRunner` transitions the job to `PUBLISHED`, `crm.AutoBinder` atomically binds the minted `media_id` into `trigger_config`, clears `pending_op_id`, enables the flow, records `crm.flow_autobound`, and emits a `flow.autobound` SSE event.
- **3 One-Click Compliant DM Flow Templates**: Added *Lead Magnet*, *Interactive Quiz*, and *VIP Support* blueprints in Web Studio (`FLOW_TEMPLATES`), each statically validated against `crm.ValidateDAG`.

#### Media Prep & Branded PDF Phase 2 (`media.prep` + `analytics_media_kit`)
- **Hardware H.264 Encoding with `libx264` Fallback (`--ffmpeg-hwaccel=none|auto`)**: `--ffmpeg-hwaccel=auto` selects `h264_videotoolbox` (macOS) or `h264_nvenc` (Linux/Windows) when supported and automatically retries once with `libx264` on any non-zero hardware encoder exit, recording `warnings[]` on fallback.
- **Multi-Frame Cover Contact Sheets (`contact_sheet_count=4..6`)**: `media_extract_cover` now samples `4..6` evenly spaced frames into a `2x2` or `3x2` JPEG contact sheet (`<= 8 MiB`) with pure-Go `5x7` bitmap timestamp overlays and `tiles[]` metadata (mutually exclusive with `auto_stage: true`, hard-blocked in `--mode=remote`).
- **Persisted `<config_dir>/media-kit.yaml`, Custom `.ttf` Override & Opt-In Typst Renderer**: Added `<config_dir>/media-kit.yaml` (`<= 256 KiB`, strict schema) persisted brand defaults, local `brand.font_override_path` (`<= 12 MiB` TrueType validation), and opt-in external Typst compilation (`--pdf-renderer=typst`, `--typst-path`) using `--root <jobDir>` injection-proof `data.json` confinement (`output_path`, `brand.logo_path`, `brand.font_override_path`, and Typst remain hard-blocked in `--mode=remote`).

#### Storage Migrations
- Added paired SQLite and PostgreSQL 17 migration `0020_studio_review_links.sql` (`studio_review_links`).

## [1.5.0] - 2026-12-29

### Added

#### Multi-Step IG DM Lead-Capture FSM, Encrypted CRM & Signed Webhook Outbox (`EPIC-34`, +6 tools in `ig.dm`)
- **Double-Opt-In Flow & CRM Tools (`--enable-ig-dm --enable-ig-autodm`)**: Added `ig_dm_flow_set` (`write`, `dry_run`, defaults to `enabled: false`, `hourly_cap` `<= 700`), `ig_dm_flow_list` (`read`), `ig_dm_flow_simulate` (`local`, 0 Meta / 0 outbox HTTP calls), `ig_dm_flow_delete` (`destructive`), `crm_leads_list` (`read`, masked email by default, audited `include_email: true`, formula-safe CSV), and `crm_lead_delete` (`destructive`, atomic GDPR Right-to-Erasure).
- **7 DAG Primitives & Version Pinning**: Supports `1..50` acyclic nodes (`send`, `quick_reply_wait`, `capture_email` with mandatory `consent_notice`, `tag`, `delay_in_window` `<= 23h`, `webhook_emit`, terminal `handoff_human` with 24h suppression) with immutable `dm_flow_versions` pinning and optimistic-CAS sessions.
- **6-Stage `PolicyGate` & Structural Ban on Bot `HUMAN_AGENT`**: `FlowDispatcher` (`FlowDMRequest`) structurally omits any `Tag` field at compile time, enforces strict 24h standard messaging windows / 7d Private Reply windows, shares atomic `dm_private_reply_claims` deduplication with `ig_autodm_rules`, and paces sends (`>= 5s` gap, `<= 2 req/s`).
- **AES-256-GCM PII & HMAC-SHA256 Signed Webhook Outbox**: Seals contact email and custom fields per record, neutralizes CSV formula characters (`=`, `+`, `-`, `@`, tab, CR), and delivers `HMAC-SHA256` signed HTTPS webhooks (`X-TIM-Event-ID`, `X-TIM-Timestamp`, `X-TIM-Signature-256`) via `netguard` SSRF defense with exponential backoff (`15s`–`1h`, max `8` attempts -> `dead_letter`) and turnkey `generic`, `n8n`, `make`, `hubspot`, and `google_sheets` presets.
- **Web Studio `Flows` & `Leads` Tabs**: Mounted `/api/v1/flows*`, `/api/v1/leads*`, and `/api/v1/outbox/dlq*` routes (fail-closed `404` unless `--enable-web-ui --enable-ig-dm --enable-ig-autodm`), adding the visual 7-node DAG Flow Builder, dry-run trace simulator, live 24h session countdowns, filterable CRM Lead Table, formula-safe CSV download, DLQ replay, and human-session-only GDPR erasure.

#### Budget-Smart Trend Radars, Official Meta Ad Library & `intel` Quota Governance (`EPIC-35`, +4 tools in `intel`)
- **Budget-Smart Trend Radars (`intel_trend_radar_manage`, `intel_trend_radar`)**: Supports up to `25` active Instagram hashtag (`ig_hashtag`, Unicode NFC normalized) and Threads keyword (`threads_keyword`) radars (`poll_interval_hours` `6..168`), enforcing a **5-slot Instagram hashtag reserve floor** (`IntelHashtagReserveFloor = 5`), IG BUC `>= 60%` `+15m` defer, Threads `70%` (`1,540/2,200`) `+1h` defer, zero-LLM deterministic clustering (format mix, untrusted hooks, co-occurring hashtags, rising n-grams, outliers with `save_as_inspiration_id`), `IGTopMediaCapNote` / `AccessTierNote`, and 30d stale item pruning (`PruneStaleRadarItems`).
- **Official Meta Ad Library (`meta_ad_library_search`)**: Queries `GET https://graph.facebook.com/v22.0/ads_archive`, derives `days_active` and `longevity_tier` (`<30d`, `30d+`, `60d+`, `90d+`), exposes EU/UK DSA transparency fields (`eu_total_reach`, `age_country_gender_reach_breakdown`), strips `access_token` / `appsecret_proof` from `ad_snapshot_url`, omits raw `paging.next`, attaches `coverage_disclaimer`, and wraps third-party creative text in `<untrusted-content>`. Added `threads-instagram-mcp intel ad-library set-token --token-stdin|--token-env=VAR` (`vault:meta.ad_library_token`).
- **Unified Quota Telemetry & Doctor Checks (`intel_quota_status`, `doctor --check=intel`)**: Added `intel_quota_status` and `6` additive `intel_*` diagnostic codes (`intel_ig_profile_ok`, `intel_ig_profile_unsupported`, `intel_ad_library_ok`, `intel_ad_library_missing`, `intel_oembed_ok`, `intel_oembed_missing`), expanding the frozen doctor code set from `45` to `51`.

#### Storage Migrations
- Added paired SQLite and PostgreSQL 17 migrations `0018_dm_flows_crm.sql` (`dm_flows`, `dm_flow_versions`, `dm_sessions`, `dm_private_reply_claims`, `dm_account_pacing`, `crm_contacts`, `crm_contact_tags`, `crm_webhook_outbox`) and `0019_intel_radars.sql` (`trend_radars`).

## [1.4.0] - 2026-12-29

### Added

#### Media Preparation, Pure-Go Image Conversion & Branded PDF Media Kit (`EPIC-31`, +2 tools in `media.prep`)
- **Optional `ffmpeg` / `ffprobe` Media Prep (`media.prep`)**: Added lazy binary discovery (`--ffmpeg-path`, `--ffprobe-path`, `--media-kit-dir`), `media_prepare_video` (`ClassLocal`, H.264/AAC MP4 normalization, `fast_remux`, 9:16 `crop`/`pad_blur`/`pad_black`/`preserve`, throttled `notifications/progress`, 30m / 16 MP bomb guards, confined `output_path`, `auto_stage`, `dry_run`), and `media_extract_cover` (`ClassLocal`, baseline JPEG cover extraction <= 8 MiB). Excluded from the 27-tool default startup profile and disabled in `--mode=remote`.
- **Pure-Go `PNG/WebP -> JPEG` (`convert_to_jpeg` on `media_stage`)**: Added zero-CGO `PNG` and `WebP` to baseline RGB JPEG conversion with white (`#FFFFFF`) alpha compositing, `DecodeConfig` decompression-bomb checks (`<= 2048x2048`, `<= 16 MP`), and `converted_from` transparency.
- **Branded PDF Media Kit (`analytics_media_kit` `format="pdf"|"both"`)**: Added pure-Go `github.com/go-pdf/fpdf` rendering with embedded gzipped `IstokWeb` Regular/Bold fonts (Latin + Cyrillic), customizable `brand` options (`accent_hex` with WCAG AA auto-contrast, `tagline`, `contact_email`, `website_url`, `logo_path`, `page_size`, up to 10 `rate_card` items), vector demographic bar charts, optional thumbnails, principal-scoped LRU resource `threads-instagram-mcp://media-kit/{id}.pdf` (`application/pdf`), `os.OpenRoot` confined `--media-kit-dir` export, and `--mode=remote` local-path rejection.
- **Doctor Media Diagnostics**: Added `media_ffmpeg_ok` and `media_ffmpeg_missing` under `doctor --check=media` (expanding the frozen doctor code set from 43 to 45).

#### Opt-In Embedded Web Studio (`EPIC-32`, `--enable-web-ui`)
- **Zero-CDN Embedded Web Studio SPA**: Added opt-in `--enable-web-ui` (`daemon` and `remote` modes only; fail-closed in `--mode=local`) plus `threads-instagram-mcp studio open` (`60s` single-use 256-bit loopback bootstrap code exchange into `HttpOnly`, `SameSite=Strict` `tim_studio_sess` cookie + `X-CSRF-Token`).
- **R5-Safe Visual Approval Inbox (`confirm.StudioDecider`)**: Executes `approve`, `reject`, `schedule`, and `reschedule` strictly inside `internal/confirm` (`ChannelWebStudio = "web_studio"`), requiring a human browser session + CSRF + `ExpectedDigest` (Bearer self-approval blocked; `ClassDestructive` requires typing `DELETE <ShortOpID>`).
- **Drag-and-Drop Calendar, Drafts Studio, Analytics PDF & Live SSE**: Added `/api/v1/calendar`, `/api/v1/drafts`, `/api/v1/analytics/*` (with 1-click PDF download), and `/api/v1/events` SSE stream with strict zero-CDN CSP headers.

#### Official-API Competitor Intelligence & Meta oEmbed Swipe-File (`EPIC-33`, +6 tools in `intel`)
- **Opt-In `intel` Toolset (`6` `ClassRead`/`ClassLocal` tools)**: Added `intel_watchlist_manage` (up to 25 active watchlists), `intel_watchlist_sync` (official `ig_business_discovery` / `threads_lookup_profile` with non-starvation `QuotaGuard` deferring IG at `>= 60%` BUC/App-Usage or open breaker and Threads at `>= 70%` 24h `profile_lookup`), `intel_watchlist_benchmark` (`7`/`30`/`90` day velocity, cadence, format mix, `>= 2.0x` breakout outliers, own-account join), `intel_oembed_lookup` (official Meta oEmbed with `omitscript=true` and raw HTML discarded), `intel_inspiration_manage`, and `intel_inspiration_list`.
- **Drafts Bridge, Resource & Retention**: Added `draft_save(source_inspiration_id=...)`, `threads-instagram-mcp://inspirations` MCP resource, and `PruneRetention` (30d untrusted text scrub preserving numeric metrics, 90d snapshot deletion, unpinned inspiration expiry) under the permanent `R7` zero-scraper guarantee.

#### Storage Migrations
- Added paired SQLite and PostgreSQL 17 migration `0017_competitor_intel.sql` (`competitor_watchlists`, `competitor_snapshots`, `inspiration_items`).

## [1.3.0] - 2026-12-29

### Added

#### Instagram Business DM Automation (`EPIC-30` / `STORY-30-01`, +1 tool in `ig.dm`)
- **Conversational DM Profile (`ig_dm_set_profile`)**: Configure or clear Instagram DM Ice Breakers (up to 4 prompts) and Persistent Menu items (up to 3 `postback` or `https://` `web_url` items) behind `confirm.Gate` and `dry_run`.
- **Rich DM Extensions (`ig_dm_send`)**: Added `quick_replies` (up to 13 items, 20-rune titles), `reply_to_mid` threaded replies, `reaction` (`react` / `unreact`), and SSRF-guarded `media_attachment` (`image`, `video`, `audio`).

#### Opt-In Comment-to-DM Webhook Rule Engine (`EPIC-30` / `STORY-30-02`, +2 double-opt-in tools in `ig.dm`)
- **Double Opt-In (`--enable-ig-dm --enable-ig-autodm`)**: Added `ig_autodm_rule_set` (`write`, `dry_run` supported) and `ig_autodm_rule_list` (`read`) for keyword/regex-free (`any`, `contains`, `word`, `exact`) Instagram comment-to-DM automation.
- **Anti-Replay, Dedup & Pacing**: Enforces unique `(rule_id, comment_id)`, `(rule_id, media_id, commenter_id)`, and `webhook_event_id` deduplication, up to 5 rotating DM and public-reply templates, and `>= 5s` per-account send pacing.

#### Reels Audio Search, Mixing & Atomic First Comment (`EPIC-30` / `STORY-30-03`, +1 tool in `ig.read`)
- **Reels Audio Discovery (`ig_search_audio`)**: Search or browse trending Instagram Reels `music` and `original_sound` tracks (`fb_login_page` / `unified` profiles only) with untrusted-content wrapping on titles and artist names.
- **`ig_publish` Mixing & `first_comment`**: Added `audio_configuration` (`audio_id`, `audio_volume`, `video_volume` `0..100`) for Reels and atomic `first_comment` chaining (`<= 2,200` runes, non-Stories) with partial-success transparency (`first_comment_id` / `first_comment_error`) so failed follow-up comments never trigger duplicate post publishes.

#### Remote OAuth 2.1 Hardening & App-Review Doctor (`EPIC-30` / `STORY-30-04`)
- **Refresh-Token Family Replay Revocation & Stateless DCR**: Added atomic refresh-token rotation and family-wide replay revocation across SQLite and PostgreSQL 17, plus optional `--remote-stateless-dcr` issuing HMAC-SHA256 self-verifying `sdcr1.` client IDs without DB persistence.
- **App-Review Readiness (`doctor --check=app-review`)**: Added `--check=app-review` and 4 additive diagnostic codes (`app_review_ok`, `app_review_scope_missing`, `app_review_dm_pending`, `app_review_discovery_pending`), expanding the frozen doctor code set from 39 to 43.

#### Experimental MCP UI Preview Resources (`EPIC-30` / `STORY-30-05`)
- **Opt-In Sandboxed `ui://` Resources (`--enable-mcp-ui`)**: Added `ui://threads-instagram-mcp/post-preview` and `ui://threads-instagram-mcp/analytics-card` with strict CSP (`default-src 'none'; style-src 'unsafe-inline'`), HTML escaping for untrusted fields, and dual `_meta.ui` / `_meta["openai/ui"]` metadata.

#### Storage Migrations
- Added paired SQLite and PostgreSQL 17 migrations `0015_ig_autodm_rules.sql` and `0016_oauth_refresh_families.sql`.

### Notes
- **MCP Tasks (`EPIC-19`) Re-check**: Re-verified upstream `modelcontextprotocol/go-sdk#626` (`SEP-1686`); still deferred pending a stable upstream release shipping server-side Tasks support. Operations continue via `op_id`, `operation_get`, and `threads-instagram-mcp://operations/{id}`.

## [1.2.0] - 2026-12-29

### Added

#### Local-First Drafts, Idea Bank & Pre-Publish Linter (`EPIC-26`, +4 tools, `drafts` toolset)
- **Draft CRUD & Promotion (`internal/drafts`)**: Added `draft_save` (`local`), `draft_list` (`read`), `draft_delete` (`local`), and `draft_promote` (`write`, routed through `confirm.Gate`, quota guard, and durable FSM into `threads_post` or `ig_publish`), plus the `threads-instagram-mcp://drafts` MCP resource.
- **Deterministic Pre-Publish Linter**: `draft_save` validates Threads 500-char / Instagram 2,200-char UTF-8 limits, carousel item bounds, hashtag counts, and near-duplicate content via bigram Jaccard similarity (`>= 0.45` warning threshold, CJK-safe) with zero Meta API calls.

#### Unified Cross-Platform Triage Inbox & Batch Moderation (`EPIC-27`, +3 tools)
- **Cross-Platform Inbox (`inbox_list`, `inbox_mark_handled`)**: Upgraded `inbox_list` to merge persisted webhooks with live Instagram comments and tags (`include_live`, `unanswered_only`, `platform`, `kind`) and added `inbox_mark_handled` (`ops`, `local`) backed by durable handled state.
- **Batch Moderation (`ig_batch_comment_actions`, `threads_batch_reply_actions`)**: Execute 1 to 50 comment or reply moderation actions sequentially with partial-failure isolation (`outcomes[]`), per-reply quota tracking, and `dry_run` preview. `ig_batch_comment_actions` dynamically escalates to `destructive` human-only confirmation (forbidding `tool_code` and `scheduled`) whenever any item in `actions[]` uses `op: "delete"`.

#### Computed Creator Analytics & Sponsorship Media Kit (`EPIC-28`, +4 tools)
- **Longitudinal Snapshots & Scheduler**: Added `analytics_snapshot` (`insights`, `local`) to capture follower counts, period metrics, and up to 50 recent media items, plus optional periodic background snapshots via `--analytics-snapshot-interval-hours` (`0` = manual, `1..168`).
- **Growth, Best-Time & Media Kit Engines**: Added `analytics_growth_report` (period-over-period deltas, format breakdown, top/bottom post rankings), `analytics_best_time` (`(weekday, hour)` scoring in any IANA timezone with optional IG `online_followers`), and `analytics_media_kit` (multi-account sponsorship Media Kit with top-3 demographics, 30d/90d format stats, top 5 posts, and ready-to-paste Markdown).

#### Context-Window Economics, Zero-Friction CLI & Publishing Pipeline (`EPIC-29`)
- **Tool Profiles (`--tools`) & Compact List Output (`format: "compact"`)**: Added `--tools=<threads|instagram|read|creator|all>` schema profiles (reducing exposed tool schemas from 66 down to 27–50 tools) and `format: "compact"` across 6 list tools (`threads_list_posts`, `threads_list_replies`, `inbox_list`, `ig_list_media`, `ig_list_comments`, `draft_list`), shrinking 25-post list output by **68.50%** while preserving strict `<untrusted-content>` escaping.
- **Zero-Friction CLI Installer & Direct Runner**: Added `threads-instagram-mcp install <client>` (`claude-desktop`, `claude-code`, `cursor`, `vscode`, `codex`) with atomic writes, timestamped `.bak` backups, and `--dry-run` unified diff preview, plus `threads-instagram-mcp call <tool>` for direct terminal execution (`0` idle MCP tokens) with deterministic exit codes (`0, 2, 3, 4, 5, 6`).
- **Global `--dry-run`, Policy Deny-List, Pre-Creation & Direct Local Video `rupload`**: Added global `--dry-run`, `--disabled-actions` / `policy.disabled_actions`, 3-phase scheduled IG container pre-creation (`--precreate-lead-minutes`), and direct local video byte streaming via `rupload.facebook.com` without an external HTTPS/S3 `video_url`.

#### Storage Migrations
- Added paired SQLite and PostgreSQL 17 migrations `0012_drafts.sql`, `0013_inbox_handled.sql`, and `0014_analytics_snapshots.sql`.

## [1.1.0] - 2026-12-29

### Added

#### Publishing Parity & Scheduling (`EPIC-21`)
- **Instagram Publishing Extensions (`ig_publish`)**: Added Trial Reels (`trial_params`), `collaborators` (up to 3 handles, `@` stripped, carousel parent-only), `user_tags`, per-slide `media[].alt_text`, `location_id`, `thumb_offset`, `is_ai_generated`, `is_paid_partnership` / `branded_content_sponsor_ids` (`fb_login_page` / `unified` only), and durable scheduled publishing (`schedule_at` via `ScheduledGrant` with `--missed-grace-minutes` late-job `MISSED` guard).
- **Threads Publishing Extensions (`threads_post`)**: Added `crossreshare_to_ig`, `crossreshare_to_ig_dark_mode`, and `allowlisted_country_codes` geo-gating; restricted carousel `is_made_with_ai` strictly to parent `CAROUSEL` containers.
- **`dry_run` Parity**: Added `dry_run: true` pre-flight validation across `ig_publish`, `ig_reply_comment`, `ig_hide_comment`, `ig_delete_comment`, `ig_dm_send`, `ig_private_reply`, `ig_toggle_comments`, `ig_delete_media`, and `ig_respond_collab_invite`.

#### Discovery, Mentions & Lookup Suite (`EPIC-22`, +7 tools)
- **Threads Discovery (`threads.read`)**: Added `threads_lookup_profile` (`GET /profile_lookup`, `GET /profile_posts`) and `threads_search_locations` (`q` -> `query` fallback wired to `BucketLocationSearch`), plus `scope_limited: "self_only_suspected"` silent-narrowing detection on `threads_search`.
- **Instagram Discovery (`ig.read`)**: Added `ig_business_discovery` (with error-code `100` minimal-field fallback), `ig_get_media` (with automatic Story-field fallback), `ig_search_hashtag` & `ig_get_hashtag_media` (Unicode NFC normalization + durable 30 unique hashtags per 7-day rolling budget in SQLite/PostgreSQL), and `ig_list_mentions` (`tags`, `mentioned_media`, `mentioned_comment`).

#### Instagram Engagement & Moderation (`EPIC-23`, +5 tools)
- **Comment-to-DM Private Reply (`ig.dm`)**: Added `ig_private_reply` (exposed only under `--enable-ig-dm`) enforcing Meta's 7-day comment window (`private_reply_window_closed`), 1,000-byte UTF-8 text validation, and 2 req/s per-account rate limiting.
- **Comments, Media Delete & Collaborations**: Added `ig_toggle_comments` (`ig.moderation`), human-only destructive `ig_delete_media` (`ig.delete`, with U35 post-error `GET` existence probe), `ig_list_collab_invites` (`ig.read`), and `ig_respond_collab_invite` (`ig.write`).

#### Meta Graph, Reconciler & Insights Hardening (`EPIC-24`)
- **Graph Signing & Reconciler**: Added automatic `HMAC-SHA256` `appsecret_proof` signing (redacted from logs/errors/audit), `2207032`/`2207051` silent-publish container probe (`OUTCOME_UNKNOWN` -> `PUBLISHED`), safe `CreateContainer` retry, cosmetic permalink fallback, expanded Meta error subcode map, and MCP `notifications/progress` keepalives during video container polling.
- **Fault-Isolated Parallel `ig_get_insights`**: Added `metric_type`, `breakdown`, and `timeframe` parameters, Reels watch/skip metrics, account engagement and `*_demographics` metrics, 100-follower privacy floor handling, and bounded concurrent fan-out with per-group `warnings[]` isolation.
- **DM & Page Discovery**: Added U41 DM `from`-field fallback enriched from webhook rows (`sender_source`) and Business Manager page discovery (`/me/businesses` owned/client pages).

#### MCP Prompts, Resources & Playbooks (`EPIC-25`)
- **MCP Prompts & Resources**: Registered 6 cross-platform MCP Prompts (`draft-thread`, `triage-inbox`, `what-worked`, `repurpose-threads-to-ig`, `analytics-report`, `trial-reel-ideation`) with optional confined `<brand-voice>` profiles and added the `threads-instagram-mcp://platform-limits` static resource.
- **Onboarding & AI Discoverability**: Added EN & RU Meta App Review playbooks (`docs/meta-app-review.md`, `docs/meta-app-review.ru.md`), legal templates (`docs/legal/`), `llms.txt`, `AGENTS.md`, and `dm_status` / `default_account_summary` in `server_diagnostics`.

## [1.0.3] - 2026-12-29

### Fixed
- **MCP Registry Publish (`.github/workflows/release.yml`)**: Strip the `version` field from OCI package entries in `server.json` before invoking `mcp-publisher publish` (keeping the version embedded in `identifier`) to satisfy live MCP Registry schema validation.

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

[Unreleased]: https://github.com/salacoste/threads-instagram-mcp/compare/v1.3.0...HEAD
[1.3.0]: https://github.com/salacoste/threads-instagram-mcp/compare/v1.2.0...v1.3.0
[1.2.0]: https://github.com/salacoste/threads-instagram-mcp/compare/v1.1.0...v1.2.0
[1.1.0]: https://github.com/salacoste/threads-instagram-mcp/compare/v1.0.3...v1.1.0
[1.0.3]: https://github.com/salacoste/threads-instagram-mcp/compare/v1.0.2...v1.0.3
[1.0.2]: https://github.com/salacoste/threads-instagram-mcp/compare/v1.0.1...v1.0.2
[1.0.1]: https://github.com/salacoste/threads-instagram-mcp/compare/v1.0.0...v1.0.1
[1.0.0]: https://github.com/salacoste/threads-instagram-mcp/releases/tag/v1.0.0
