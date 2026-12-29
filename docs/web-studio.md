# Embedded Web Studio (`--enable-web-ui`)

*Читать на русском: [web-studio.ru.md](web-studio.ru.md)*

`threads-instagram-mcp` (`v1.5.0`) ships an optional, zero-CDN embedded Web Studio SPA (`--enable-web-ui`) for visual human approval of pending operations, drag-and-drop scheduling, draft editing, analytics with 1-click PDF Media Kit downloads, and (when `--enable-ig-dm --enable-ig-autodm` are active) visual DM flow building and encrypted CRM lead management.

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
- **Live SSE stream** (`GET /api/v1/events`): Server-Sent Events stream pushing approval, job, inbox, and CRM flow/lead updates (`crm.flow.updated`, `crm.lead.updated`, `crm.lead.erased`, `crm.handoff_human`); SSE connections are revoked immediately when a user logs out or a session expires.

## Visual DM Flow Builder (`Flows`) & CRM Lead Table + Outbox DLQ (`Leads`)

When `--enable-web-ui`, `--enable-ig-dm`, and `--enable-ig-autodm` are all enabled together (`features.crm_flows: true` in `/api/v1/session`), Web Studio mounts two additional tabs and REST route groups (which otherwise fail closed with `404` and stay hidden in the UI):

- **Visual DAG Flow Builder (`Flows` tab)**: Backed by `GET/POST /api/v1/flows`, `GET/PUT/DELETE /api/v1/flows/{id}`, `POST /api/v1/flows/{id}/validate`, `POST /api/v1/flows/{id}/simulate`, `POST /api/v1/flows/{id}/toggle`, and `GET /api/v1/flows/{id}/sessions`. Compose up to `50` acyclic nodes across the `7` primitives (`send`, `quick_reply_wait`, `capture_email`, `tag`, `delay_in_window`, `webhook_emit`, `handoff_human`), lint DAG rules, run `0`-external-call dry-run simulations, toggle active flows, and inspect active sessions with live 24h window countdowns.
- **CRM Lead Table & Outbox DLQ (`Leads` tab)**: Backed by `GET /api/v1/leads`, `GET /api/v1/leads/{contact_id}`, `POST/DELETE /api/v1/leads/{contact_id}/tags`, `GET /api/v1/leads/export.csv`, `DELETE /api/v1/leads/{contact_id}`, `GET /api/v1/outbox/dlq`, and `POST /api/v1/outbox/dlq/{id}/replay`. Filter encrypted leads with masked emails (`email_masked`), manage tags, download formula-safe CSV exports (audited), replay dead-lettered HMAC webhook deliveries, and execute GDPR Right-to-Erasure (requires human browser cookie session + CSRF + confirmation phrase `DELETE` or matching `contact_id`; Bearer tokens are blocked).

```sh
# Start daemon Web Studio with Visual Flow Builder & CRM Leads enabled
threads-instagram-mcp serve --mode=daemon --enable-web-ui --enable-ig-dm --enable-ig-autodm --bind=127.0.0.1 --port=8765 --kek-file="$HOME/.threads-instagram-mcp/kek.key"
```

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
