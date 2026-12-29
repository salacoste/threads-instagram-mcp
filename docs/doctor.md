# Doctor Diagnostic Codes Reference

*Читать на русском: [doctor.ru.md](doctor.ru.md)*

Run `threads-instagram-mcp doctor` to check configuration, Key Encryption Key (KEK), SQLite WAL store, connected accounts, 90-day grants, 2027-03-22 eligibility, media staging/probing, quotas/breakers, audit hash chain, remote security, App Review readiness, and intelligence capabilities (`--check=intel`).

```sh
threads-instagram-mcp doctor --check=all --json
```

Exit codes: `0` when all checks pass (warnings allowed), `1` when one or more checks fail, and `2` on invalid CLI flags.

## account_ineligible

- **Check:** `accounts` | **Status:** `fail`
- **Meaning:** The connected Threads account does not satisfy Meta's public 18+ profile requirement.
- **Fix:** Ensure the account (`@<handle>`) is a public profile owned by a user 18+ and reconnect it via `accounts_connect` or `accounts import`.

## account_reauth_required

- **Check:** `accounts` | **Status:** `fail`
- **Meaning:** The connected account is marked `reauth_required` after Meta rejected credentials or revoked authorization.
- **Fix:** Reconnect `@<handle>` via OAuth (`accounts_connect`) or import a fresh long-lived token with `accounts import`.

## accounts_none

- **Check:** `accounts` | **Status:** `warn`
- **Meaning:** No active connected accounts were found for the principal in SQLite.
- **Fix:** Run `threads-instagram-mcp accounts import --platform=threads --token-stdin` or connect an account via OAuth (`accounts_connect`).

## accounts_ok

- **Check:** `accounts` | **Status:** `ok`
- **Meaning:** One or more active connected accounts exist with all required scopes for the enabled toolsets.
- **Fix:** No action required.

## app_review_discovery_pending

- **Check:** `app_review` | **Status:** `warn`
- **Meaning:** The connected account lacks Meta App Review approval or a compatible Instagram auth profile for discovery features (`threads_profile_discovery`, or `fb_login_page`/`unified` with `instagram_basic` for `business_discovery` and hashtag search).
- **Fix:** Complete Meta App Review for `threads_profile_discovery` (see [Meta App Review](meta-app-review.md)) or connect Instagram via `fb_login_page`/`unified` and reconnect `@<handle>`.

## app_review_dm_pending

- **Check:** `app_review` | **Status:** `warn`
- **Meaning:** The connected Instagram account is missing `instagram_manage_messages` (or `HUMAN_AGENT` when `ig_dm.human_agent_enabled` is enabled), which requires Meta App Review approval.
- **Fix:** Complete Meta App Review for `instagram_manage_messages` (and `HUMAN_AGENT` if enabled, see [Meta App Review](meta-app-review.md)) and reconnect `@<handle>`.

## app_review_ok

- **Check:** `app_review` | **Status:** `ok`
- **Meaning:** All connected accounts satisfy the Meta App Review scope requirements for Standard Publish, IG Discovery, IG DMs, and Threads Profile Discovery.
- **Fix:** No action required.

## app_review_scope_missing

- **Check:** `app_review` | **Status:** `warn`
- **Meaning:** No connected accounts were found, or one or more accounts are missing standard publish scopes (`threads_basic`/`threads_content_publish` or `instagram_basic`/`instagram_content_publish`).
- **Fix:** Request the missing standard publish scopes in your Meta App Dashboard (see [Meta App Review](meta-app-review.md)) and reconnect `@<handle>`.

## audit_chain_broken

- **Check:** `audit_chain` | **Status:** `fail`
- **Meaning:** The tamper-evident SHA-256 hash chain in `audit_log` failed verification at `first_bad_seq`.
- **Fix:** Investigate unauthorized modifications in `audit_log` starting at `first_bad_seq` using `threads-instagram-mcp audit verify` and restore from a verified backup.

## audit_chain_error

- **Check:** `audit_chain` | **Status:** `fail`
- **Meaning:** `doctor` could not read or verify the `audit_log` table due to a database or permissions error.
- **Fix:** Check SQLite database file integrity, permissions, and `--db-path`.

## audit_chain_ok

- **Check:** `audit_chain` | **Status:** `ok`
- **Meaning:** The `audit_log` hash chain is intact across all recorded entries.
- **Fix:** No action required.

## breaker_open

- **Check:** `quota_breakers` | **Status:** `fail`
- **Meaning:** The per-account write circuit breaker is open after repeated upstream failures or rate-limit errors.
- **Fix:** Wait until `<resets_at>` or, once the upstream issue is resolved, run `threads-instagram-mcp breaker reset --account=<handle>`.

## check_skipped

- **Check:** `all` | **Status:** `skip`
- **Meaning:** A downstream check was skipped because a prerequisite check (`config`, `kek`, or `store`) failed.
- **Fix:** Resolve the earlier failing prerequisite check and re-run `threads-instagram-mcp doctor`.

## config_invalid

- **Check:** `config` | **Status:** `fail`
- **Meaning:** Configuration loading or validation failed (unknown key, invalid `--mode` / `--log-level`, or missing `--public-url` in `remote` mode).
- **Fix:** Fix the invalid configuration keys or flags and verify with `threads-instagram-mcp config show`.

## config_ok

- **Check:** `config` | **Status:** `ok`
- **Meaning:** Effective configuration loaded and passed validation.
- **Fix:** No action required.

## grant_expired

- **Check:** `tokens_grant` | **Status:** `fail`
- **Meaning:** The 90-day Meta Threads data-access grant for the account has expired.
- **Fix:** Reconnect `@<handle>` through Meta OAuth to renew the 90-day data-access grant.

## grant_expiring

- **Check:** `tokens_grant` | **Status:** `warn`
- **Meaning:** The 90-day Meta Threads data-access grant expires within 14 days.
- **Fix:** Reconnect `@<handle>` through Meta OAuth before grant expiry to renew the 90-day grant.

## intel_ad_library_missing

- **Check:** `intel` | **Status:** `warn`
- **Meaning:** Neither a sealed `vault:meta.ad_library_token` nor a connected `fb_login_page`/`unified` Instagram account was found for `meta_ad_library_search`.
- **Fix:** Run `threads-instagram-mcp intel ad-library set-token --token-stdin` or connect an Instagram account via `fb_login_page` or `unified`.

## intel_ad_library_ok

- **Check:** `intel` | **Status:** `ok`
- **Meaning:** Meta Ad Library credentials are available from the encrypted vault or a compatible connected Instagram account.
- **Fix:** No action required.

## intel_ig_profile_ok

- **Check:** `intel` | **Status:** `ok`
- **Meaning:** At least one connected Instagram account uses `fb_login_page` or `unified`, enabling Business Discovery, hashtag search, and Trend Radars.
- **Fix:** No action required.

## intel_ig_profile_unsupported

- **Check:** `intel` | **Status:** `warn`
- **Meaning:** No Instagram `fb_login_page` or `unified` account is connected (or connected accounts use `ig_login`), so Instagram Business Discovery and hashtag Trend Radars are unavailable.
- **Fix:** Connect an Instagram account via `fb_login_page` or `unified` auth profile to enable Business Discovery, hashtag search, and Trend Radars.

## intel_oembed_missing

- **Check:** `intel` | **Status:** `warn`
- **Meaning:** No connected Instagram or Threads account token is available to authenticate `intel_oembed_lookup` calls.
- **Fix:** Connect an Instagram or Threads account with Meta oEmbed Read access to enable `intel_oembed_lookup` enrichment.

## intel_oembed_ok

- **Check:** `intel` | **Status:** `ok`
- **Meaning:** A connected Instagram or Threads account token is available for Meta oEmbed Read lookups.
- **Fix:** No action required.

## kek_mismatch

- **Check:** `kek` | **Status:** `fail`
- **Meaning:** The active KEK cannot decrypt existing sealed rows in `tokens`, `meta_apps`, or `vault_items`.
- **Fix:** Restore the original KEK used to encrypt the database, or rotate from the old KEK to the new KEK using `threads-instagram-mcp keys rotate`.

## kek_ok

- **Check:** `kek` | **Status:** `ok`
- **Meaning:** A valid 256-bit KEK was resolved and verified against sealed records if present.
- **Fix:** No action required.

## kek_permissions

- **Check:** `kek` | **Status:** `fail`
- **Meaning:** The KEK file permissions are too permissive (must be `0600` and owned by the current user).
- **Fix:** Run `chmod 600` on the KEK file (`--kek-file`).

## kek_unavailable

- **Check:** `kek` | **Status:** `fail`
- **Meaning:** No valid 256-bit KEK was found in the OS keyring, `THREADS_INSTAGRAM_MCP_KEK`, or `--kek-file`.
- **Fix:** Configure a KEK via OS keyring (`threads-instagram-mcp/kek`), `THREADS_INSTAGRAM_MCP_KEK`, or a `chmod 600` file passed with `--kek-file`.

## media_ffmpeg_missing

- **Check:** `media` | **Status:** `warn`
- **Meaning:** Optional external `ffmpeg`/`ffprobe` binaries (or required H.264/AAC encoders) were not found or are disabled; pure-Go validation and built-in PDF Media Kit export remain fully active.
- **Fix:** Install `ffmpeg` and `ffprobe` (or set `--ffmpeg-path` / `media.ffmpeg_path`) to enable optional `media_prepare_video` and `media_extract_cover`.

## media_ffmpeg_ok

- **Check:** `media` | **Status:** `ok`
- **Meaning:** Optional external `ffmpeg` and `ffprobe` binaries with required H.264 and AAC encoders are available for local media preparation.
- **Fix:** No action required.

## media_ok

- **Check:** `media` | **Status:** `ok`
- **Meaning:** Media host staging, public HTTP probing (`200 OK` without redirects), and cleanup succeeded (or media host is `none`).
- **Fix:** No action required.

## media_probe_failed

- **Check:** `media` | **Status:** `fail`
- **Meaning:** Meta-style HTTP `GET`/`HEAD` probing of the staged media URL failed (non-200 status, redirect, TLS/DNS error, or wrong content type).
- **Fix:** Verify the media URL returns HTTP `200` without redirects and check `--public-url`; for presigned S3 failures, switch to `--media-url=public`.

## media_stage_failed

- **Check:** `media` | **Status:** `fail`
- **Meaning:** Staging a test asset to the configured media host (`self` or `s3`) failed.
- **Fix:** Check media host configuration, S3 credentials/bucket/endpoint, database access, and `--public-url`.

## public_url_missing

- **Check:** `remote_security` | **Status:** `fail`
- **Meaning:** `remote` mode requires `--public-url` (or `public_url` in config), which is currently empty.
- **Fix:** Set `--public-url=https://...` when running in `remote` mode.

## public_url_not_https

- **Check:** `remote_security` | **Status:** `fail`
- **Meaning:** `--public-url` in `remote` mode does not use `https://` (and `--allow-insecure-public-url` is not enabled).
- **Fix:** Configure an `https://` URL for `--public-url` in `remote` mode.

## public_url_unreachable

- **Check:** `remote_security` | **Status:** `fail`
- **Meaning:** Probing `<public-url>/healthz` did not return HTTP `200`.
- **Fix:** Verify `<public-url>/healthz` is publicly reachable through your TLS reverse proxy and returns HTTP `200`.

## quota_exhausted

- **Check:** `quota_breakers` | **Status:** `fail`
- **Meaning:** A publishing or reply quota bucket has reached or exceeded its rolling 24-hour limit (`used >= limit`).
- **Fix:** Wait until `<resets_at>` before issuing additional write operations.

## quota_near_limit

- **Check:** `quota_breakers` | **Status:** `warn`
- **Meaning:** Quota usage for a bucket is at or above 90% of its rolling 24-hour limit.
- **Fix:** Slow down write operations or wait until `<resets_at>`.

## quota_ok

- **Check:** `quota_breakers` | **Status:** `ok`
- **Meaning:** Quota usage is below 90% and no write circuit breakers are open.
- **Fix:** No action required.

## remote_kek_missing

- **Check:** `remote_security` | **Status:** `fail`
- **Meaning:** `remote` mode requires a working KEK provider, which is missing or unreadable.
- **Fix:** Configure a valid KEK provider (`--kek-file`, `THREADS_INSTAGRAM_MCP_KEK`, or OS keyring) before starting `remote` mode.

## remote_security_ok

- **Check:** `remote_security` | **Status:** `ok`
- **Meaning:** Remote HTTPS `--public-url`, health endpoint reachability, and KEK checks all passed.
- **Fix:** No action required.

## remote_security_skipped

- **Check:** `remote_security` | **Status:** `skip`
- **Meaning:** Remote security checks are skipped because `--mode` is `local` or `daemon`.
- **Fix:** No action required outside `remote` mode.

## rule_2027_public_18plus

- **Check:** `tokens_grant` | **Status:** `warn`
- **Meaning:** Reminder emitted prior to `2027-03-22T00:00:00Z` that Meta Threads API access will require public 18+ profiles.
- **Fix:** Ensure `@<handle>` is a public profile owned by a user 18+ before `2027-03-22T00:00:00Z`.

## scope_missing

- **Check:** `accounts` | **Status:** `fail`
- **Meaning:** The account's granted Meta scopes are missing one or more scopes required by the enabled `--toolsets`.
- **Fix:** Add the missing scopes in your Meta App Dashboard (see [Meta App Setup](meta-app-setup.md#scopes)) and reconnect `@<handle>`.

## store_migrations_pending

- **Check:** `store` | **Status:** `fail`
- **Meaning:** The SQLite database has unapplied schema migrations.
- **Fix:** Run migrations by opening the database with a standard CLI or server command (for example `accounts list` or `serve`).

## store_not_wal

- **Check:** `store` | **Status:** `warn`
- **Meaning:** The SQLite database is not using `WAL` journal mode.
- **Fix:** Enable WAL journal mode (`PRAGMA journal_mode=WAL;`) on the SQLite database file.

## store_ok

- **Check:** `store` | **Status:** `ok`
- **Meaning:** The SQLite database opened cleanly, is in WAL mode, and has all migrations applied.
- **Fix:** No action required.

## store_unavailable

- **Check:** `store` | **Status:** `fail`
- **Meaning:** The SQLite database file does not exist, is a directory, or cannot be opened.
- **Fix:** Verify `--db-path` points to a writable directory/file and initialize it with a standard command if new.

## token_expired

- **Check:** `tokens_grant` | **Status:** `fail`
- **Meaning:** The stored long-lived Threads access token has passed its `expires_at` timestamp.
- **Fix:** Reconnect `@<handle>` via OAuth (`accounts_connect`) or import a fresh long-lived token via `accounts import`.

## token_expiring

- **Check:** `tokens_grant` | **Status:** `warn`
- **Meaning:** The stored long-lived Threads access token expires in less than 7 days.
- **Fix:** Refresh or reconnect `@<handle>` before token expiry.

## token_invalid

- **Check:** `tokens_grant` | **Status:** `fail`
- **Meaning:** The account has no decryptable or valid token record in `tokens`.
- **Fix:** Reconnect `@<handle>` via OAuth or import a valid long-lived token with `accounts import`.

## tokens_grant_ok

- **Check:** `tokens_grant` | **Status:** `ok`
- **Meaning:** Stored tokens and 90-day data-access grants are valid and not nearing expiry.
- **Fix:** No action required.
