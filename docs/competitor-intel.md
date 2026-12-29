# Official-API Competitor Intelligence & Inspiration Swipe-File (`intel`)

*Читать на русском: [competitor-intel.ru.md](competitor-intel.ru.md)*

`threads-instagram-mcp` (`v1.4.0`) introduces the opt-in `intel` toolset (`6` tools, `EPIC-33`) for longitudinal competitor benchmarking and an R3-clean Meta oEmbed inspiration swipe-file bridged directly to local drafts.

## Opt-In `intel` Toolset (6 Read/Local Tools)

The `intel` toolset is excluded from the 27-tool default startup profile. Enable it via `--tools=read`, `--tools=creator`, `--tools=all`, or `--toolsets=...,intel`. All `6` tools are `ClassRead` or `ClassLocal` (zero Meta writes), so they work under `--readonly` and `--dry-run`:

| Tool | Class | Meta API Calls | Purpose |
|---|---|---|---|
| `intel_watchlist_manage` | `local` | 0 | Add, pause, resume, remove (cascade snapshot erasure), or list up to `25` active competitor watchlists (`cadence_hours` `6..168`) |
| `intel_watchlist_sync` | `local` | Official API | Run quota-guarded longitudinal sync for one or all active watchlists (supports `dry_run`) |
| `intel_watchlist_benchmark` | `read` | 0 | Compute competitor velocity, posting cadence, format mix, engagement rate, `>= 2.0x` median breakout outliers, and optional `benchmark_account` comparison (`7`/`30`/`90` days) |
| `intel_oembed_lookup` | `read` | Official oEmbed | Resolve metadata for allowlisted HTTPS `instagram.com`, `threads.net`, or `threads.com` URLs with `omitscript=true` and raw HTML discarded |
| `intel_inspiration_manage` | `local` | Optional oEmbed | Save, tag/pin, or delete principal-scoped swipe-file items with graceful `oembed_enriched=false` fallback |
| `intel_inspiration_list` | `read` | 0 | Filter and paginate swipe-file items (`platform`, `tag`, `pinned`, `format: "json" | "compact"`) |

```sh
threads-instagram-mcp serve --mode=local --tools=creator
threads-instagram-mcp call intel_watchlist_manage --toolsets=intel --args='{"action":"add","platform":"threads","target_username":"EXAMPLE_COMPETITOR","cadence_hours":24}' --json
```

## Official-API Watchlists & Non-Starvation `QuotaGuard`

Watchlist syncs (`intel_watchlist_sync`) use strictly official Meta endpoints and respect account auth-profile boundaries:

- **Instagram (`ig_business_discovery`)**: Requires a `fb_login_page` or `unified` account (`ig_login` accounts cannot call Business Discovery and return `unsupported_profile`).
- **Threads (`threads_lookup_profile`)**: Queries public Threads profile and recent posts via official Threads discovery.
- **Non-starvation `QuotaGuard`**: Prevents background competitive polling from starving your own publishing or engagement quota:
  - **Instagram**: Automatically defers sync by `+15m` whenever `X-Business-Use-Case-Usage` or `X-App-Usage` peak utilization reaches `>= 60%`, or when the per-account write `quota.Breaker` is open.
  - **Threads**: Automatically defers sync by `+1h` whenever rolling 24-hour `profile_lookup` calls reach `>= 70%` (`700` out of the `1000` default daily budget).

## R3-Clean Meta oEmbed Swipe-File & Drafts Bridge

`intel_oembed_lookup` and `intel_inspiration_manage` call only Meta's official oEmbed endpoints (`graph.facebook.com` `v22.0` for Instagram, `graph.threads.net` `v1.0` for Threads):

- **URL canonicalization & host allowlist**: Enforces `https://` only, rejects userinfo and IP literals, accepts only official Instagram/Threads domains, and strips tracking query parameters (`?igsh=`, `?utm_*`).
- **HTML discarded (`omitscript=true`)**: Raw embed HTML is never stored or forwarded to the LLM; third-party fields (`author_name`, `provider_name`, `title`) are wrapped in structured `untrusted` metadata.
- **Graceful fallback**: If `meta_oembed_read` is not yet approved on your Meta App, `intel_inspiration_manage(action="save", enrich_oembed=true)` still saves the item locally with `oembed_enriched: false` and an `oembed_warning`.
- **Drafts bridge & MCP resource**: Pass `source_inspiration_id` to `draft_save` (`drafts` toolset) to turn any saved swipe-file item into a local draft, or read `threads-instagram-mcp://inspirations` to inspect your principal-scoped swipe-file.

```sh
threads-instagram-mcp call intel_inspiration_manage \
  --toolsets=intel \
  --args='{"action":"save","platform":"instagram","url":"https://www.instagram.com/p/EXAMPLE_SHORTCODE/","tags":["hook","carousel"],"pinned":true,"enrich_oembed":true}' \
  --json
```

## 30d/90d Retention Pruning & Permanent `R7` Zero-Scraper Guarantee

Migration `0017_competitor_intel.sql` (SQLite WAL & PostgreSQL 17 parity) separates numeric metrics from untrusted third-party text so retention pruning preserves your longitudinal charts without keeping stale third-party copy:

- **Day 30+ text scrub**: `PruneRetention` scrubs `competitor_snapshots.profile_text_json` (`{}`) and `recent_posts_json` (`[]`) after 30 days (`text_scrubbed_at` stamped) while keeping numeric `followers_count`, `media_count`, and `metrics_json` intact.
- **Day 90+ snapshot deletion**: Numeric `competitor_snapshots` rows older than 90 days are hard-deleted.
- **Inspiration expiry & pinning**: Non-pinned `inspiration_items` expire automatically after their retention window (`expires_at`), while `pinned: true` items are preserved indefinitely until deleted or unpinned.
- **Permanent `R7` zero-scraper guarantee**: `threads-instagram-mcp` never scrapes HTML pages, never uses headless browsers, and never calls unofficial Meta endpoints.
