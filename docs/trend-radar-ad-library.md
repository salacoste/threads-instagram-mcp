# Budget-Smart Trend Radars, Official Meta Ad Library & `intel` Quota Governance

*Читать на русском: [trend-radar-ad-library.ru.md](trend-radar-ad-library.ru.md)*

`threads-instagram-mcp` (`v1.5.0`) expands the opt-in `intel` toolset from `6` to `10` tools (`EPIC-35`), adding budget-smart Instagram hashtag & Threads keyword Trend Radars, an official Meta Ad Library search tool, unified intelligence quota telemetry, and `doctor --check=intel`.

## 4 New `intel` Tools (10 Total in `intel`)

Enable `intel` via `--tools=read`, `--tools=creator`, `--tools=all`, or `--toolsets=...,intel`. All `4` new tools are `ClassRead` or `ClassLocal` (zero Meta writes), so they remain active under `--readonly` and `--dry-run`:

| Tool | Class | Meta API Calls | Purpose |
|---|---|---|---|
| `intel_trend_radar_manage` | `local` | 0 | Add, pause, resume, remove, or list up to `25` active Instagram hashtag (`ig_hashtag`) or Threads keyword (`threads_keyword`) radars (`poll_interval_hours` `6..168`) |
| `intel_trend_radar` | `read` | On `refresh: true` | Read or budget-guardedly refresh deterministic zero-LLM clustering reports (format mix, untrusted hooks, co-occurring hashtags, rising n-grams, breakout outliers) |
| `meta_ad_library_search` | `read` | Official `ads_archive` | Query `GET https://graph.facebook.com/v22.0/ads_archive` with `days_active`, EU/UK DSA reach/breakdown fields, token-stripped snapshot URLs, and mandatory coverage disclaimer |
| `intel_quota_status` | `read` | 0 | Report unified headroom across IG 30/7d hashtag budget (with 5-slot reserve floor), IG BUC usage, Threads 24h buckets, active watchlists/radars, Ad Library, and oEmbed readiness |

```sh
# 1. Create a budget-smart Instagram hashtag trend radar (zero Meta API calls)
threads-instagram-mcp call intel_trend_radar_manage \
  --toolsets=intel \
  --args='{"action":"add","platform":"instagram","kind":"ig_hashtag","account":"EXAMPLE_IG_ACCOUNT","query":"#golang","search_mode":"top","poll_interval_hours":24}' \
  --json

# 2. Refresh or read deterministic trend clustering
threads-instagram-mcp call intel_trend_radar \
  --toolsets=intel \
  --args='{"refresh":true,"limit":25,"format":"json"}' \
  --json
```

## Budget-Smart Trend Radars & Non-Starvation Floor

Trend Radars (`intel_trend_radar_manage`, `intel_trend_radar`) prevent background trend discovery from exhausting your interactive publishing or search budgets:

- **5-slot Instagram hashtag reserve floor (`IntelHashtagReserveFloor = 5`)**: Meta limits Instagram hashtag lookups to `30` unique hashtags per rolling `7` days. Background and auto radar polls automatically defer whenever `remaining <= 5` slots, always reserving at least `5` slots for interactive `ig_search_hashtag` calls. Resolved hashtag IDs are cached on the radar row so repeat polls reuse the cached ID.
- **IG BUC/App-Usage guard (`>= 60%`)**: If `X-Business-Use-Case-Usage` or `X-App-Usage` reaches `>= 60%` (or the write circuit breaker is open), Instagram radar polling defers by `+15m`.
- **Threads 70% non-starvation cap**: Threads `threads_keyword` radars defer by `+1h` whenever rolling 24h `keyword_search` usage reaches `>= 70%` (`1,540` of `2,200`), matching the `70%` (`700` of `1,000`) cap on `profile_lookup` watchlists.
- **Proactive policy & tier notes**: Instagram radars emit `ig_top_media_cap_note` (warning of Meta's ~200-result cap on `top_media` effective Feb 2027), and Threads radars emit `access_tier_note` (`self_only_suspected`) when `threads_keyword_search` Advanced Access is not yet active.
- **Zero-LLM deterministic clustering & 30d stale pruning**: `AnalyzeRadarItems` extracts format distribution, opening hooks (`<= 100` runes wrapped in `<untrusted-content>`), co-occurring hashtags, rising 2-gram/3-gram phrases, and outliers (`save_as_inspiration_id` ready for `intel_inspiration_manage`). `PruneStaleRadarItems` scrubs `last_items_json` older than `30` days.

## Official Meta Ad Library (`meta_ad_library_search`)

`meta_ad_library_search` queries Meta's official `GET https://graph.facebook.com/v22.0/ads_archive` endpoint and applies strict security and transparency rules:

- **Token resolution & `access_token` stripping**: Reads the sealed `vault:meta.ad_library_token` first (or falls back to a connected `fb_login_page`/`unified` account token) and strips `access_token` and `appsecret_proof` query parameters from every `ad_snapshot_url` before returning results.
- **Creative longevity & EU/UK DSA transparency**: Computes `days_active` (`now - ad_delivery_start_time`) and `longevity_tier` (`<30d`, `30d+`, `60d+`, `90d+`), and preserves `eu_total_reach`, `impressions`, `spend`, `currency`, and `age_country_gender_reach_breakdown` where provided by Meta.
- **Pagination & disclaimer safety**: Exposes only the opaque `next_cursor` (`after`) token—never raw `paging.next` URLs—attaches a mandatory `coverage_disclaimer`, and wraps all third-party creative text in `<untrusted-content>` (`source: "meta_ad_library"`).

```sh
# Seal a dedicated Meta Ad Library token into the encrypted vault (never pass tokens in argv)
printf '%s\n' 'EXAMPLE_AD_LIBRARY_TOKEN' | threads-instagram-mcp intel ad-library set-token --token-stdin

# Search active Instagram/Threads ads in EU/UK/US markets
threads-instagram-mcp call meta_ad_library_search \
  --toolsets=intel \
  --args='{"ad_reached_countries":["DE","GB","US"],"search_terms":"developer tools","publisher_platforms":["INSTAGRAM","THREADS"],"ad_active_status":"ACTIVE","limit":10}' \
  --json
```

## Unified Quota Telemetry (`intel_quota_status`) & `doctor --check=intel`

- **`intel_quota_status`**: Aggregates live usage and headroom across `ig_hashtag_budget` (showing `used`, `limit`, `remaining`, `reserve_floor: 5`, and `auto_poll_budget_available`), `ig_buc_usage`, `threads_keyword_search`, `threads_profile_lookup`, `active_watchlists`, `active_radars`, `ad_library_ready`, and `oembed_ready`.
- **`doctor --check=intel`**: Verifies Instagram auth profile compatibility (`intel_ig_profile_ok` / `intel_ig_profile_unsupported`), Meta Ad Library token availability (`intel_ad_library_ok` / `intel_ad_library_missing`), and Meta oEmbed Read readiness (`intel_oembed_ok` / `intel_oembed_missing`). See [Doctor Reference](doctor.md).

```sh
threads-instagram-mcp call intel_quota_status --toolsets=intel --json
threads-instagram-mcp doctor --check=intel --kek-file="$HOME/.threads-instagram-mcp/kek.key" --json
```
