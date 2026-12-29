# Embedded Web Studio (`--enable-web-ui`)

*Читать на русском: [web-studio.ru.md](web-studio.ru.md)*

`threads-instagram-mcp` (`v1.4.0`) ships an optional, zero-CDN embedded Web Studio SPA (`--enable-web-ui`) for visual human approval of pending operations, drag-and-drop scheduling, draft editing, and analytics with 1-click PDF Media Kit downloads.

## Opt-In Activation & Loopback Bootstrap

The Web Studio is **disabled by default**: without `--enable-web-ui`, no `/studio` or `/api/v1/*` routes are mounted and requests return `404`.

- **Supported modes**: `--mode=daemon --enable-web-ui` and `--mode=remote --enable-web-ui`.
- **Fail-closed stdio guard**: `--mode=local --enable-web-ui` is rejected at startup because stdio mode cannot bind a network socket.
- **One-command loopback launch**: In daemon mode, `threads-instagram-mcp studio open` (supports `--host`, `--port`, `--no-open`, `--db`, `--db-path`, `--kek-file`) mints a single-use 256-bit `60s` bootstrap code and opens `/studio` without ever putting the raw daemon bearer token into a URL or browser history.

```sh
# 1. Start the local HTTP daemon with Web Studio enabled
threads-instagram-mcp serve --mode=daemon --enable-web-ui --bind=127.0.0.1 --port=8765 --kek-file="$HOME/.threads-instagram-mcp/kek.key"

# 2. Mint a single-use 60s bootstrap code and open the Studio in your browser
threads-instagram-mcp studio open --port=8765 --kek-file="$HOME/.threads-instagram-mcp/kek.key"
```

## R5-Safe Visual Approval Inbox (`StudioDecider`)

Pending `write` and `destructive` operations appear in the Studio Approvals Inbox backed by `confirm.StudioDecider` (`ChannelWebStudio = "web_studio"`):

- **Invariant R5 preserved**: `confirm.Approval` is minted strictly inside `internal/confirm` and never crosses package boundaries.
- **Bearer self-approval blocked**: Approval decisions (`POST /api/v1/approvals/{op_id}/decision`) require a real human browser session cookie (`authKindCookie` with non-empty `SessionID`) plus `X-CSRF-Token`. AI or automation clients authenticating with an `Authorization: Bearer` token are strictly rejected (`human_session_required`).
- **Digest & re-confirmation binding**: Every decision verifies `ExpectedDigest` against the stored operation `payload_digest`. `ClassDestructive` operations additionally require typing the exact confirmation phrase `DELETE <ShortOpID>` before approval is accepted.

## Drag-and-Drop Calendar, Drafts & Analytics PDF

- **Drag-and-Drop Calendar** (`GET /api/v1/calendar`, `PATCH /api/v1/calendar/items/{id}/reschedule`): Unified timeline of scheduled Meta jobs and target-dated local drafts, overlaid with `analytics_best_time` slot scores. Dragging an item reschedules drafts directly or updates eligible scheduled operations.
- **Drafts Studio** (`GET/POST /api/v1/drafts`, `PUT/DELETE /api/v1/drafts/{id}`, `POST /api/v1/drafts/{id}/lint`, `POST /api/v1/drafts/{id}/promote`): Edit Threads/Instagram drafts, run deterministic pre-publish linting (UTF-8 limits, hashtags, bigram Jaccard similarity), and promote drafts into the human approval queue.
- **Analytics + 1-Click PDF** (`GET /api/v1/analytics/growth`, `GET /api/v1/analytics/best-time`, `GET /api/v1/analytics/media-kit?format=pdf`, `POST /api/v1/analytics/snapshot`): View period-over-period growth, best posting windows, and download the branded pure-Go PDF Media Kit in one click.
- **Live SSE stream** (`GET /api/v1/events`): Server-Sent Events stream pushing approval, job, and inbox updates; SSE connections are revoked immediately when a user logs out or a session expires.

## Daemon vs. Remote Auth & Strict CSP

| Control | `--mode=daemon --enable-web-ui` | `--mode=remote --enable-web-ui` |
|---|---|---|
| Network surface | Loopback only (`127.0.0.1` / `localhost` / `::1`) | Behind HTTPS reverse proxy (`--public-url=https://...`) |
| Browser login | `60s` single-use bootstrap exchange -> `tim_studio_sess` (`HttpOnly`, `SameSite=Strict`, `12h` TTL) | OAuth 2.1 session cookie (`authserver.SessionStore`) |
| CSRF & Origin | `Host` / `Origin` / `Sec-Fetch-Site` DNS-rebinding guards + `http.CrossOriginProtection` + `X-CSRF-Token` | Trusted `--public-url` origin + `http.CrossOriginProtection` + `X-CSRF-Token` |
| Bearer API access | Optional read/draft/analytics calls; **approval decisions blocked** | Scoped OAuth Bearer token for read/draft/analytics; **approval decisions blocked** |

Every Web Studio response enforces a strict zero-CDN `Content-Security-Policy` header:

```text
default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data: blob:; connect-src 'self'; font-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'
```
