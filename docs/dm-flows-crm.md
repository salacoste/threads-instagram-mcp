# Multi-Step Instagram DM Flows, Encrypted CRM & Signed Webhook Outbox

*Читать на русском: [dm-flows-crm.ru.md](dm-flows-crm.ru.md)*

`threads-instagram-mcp` (`v1.6.0`) provides a policy-safe, multi-step Instagram DM lead-capture FSM, an envelope-encrypted contact CRM with atomic GDPR erasure, a transactional HMAC-SHA256 signed webhook outbox (`EPIC-34`, `6` tools in `ig.dm`), Calendar-to-Flow auto-binding (`pending_op_id`), and 3 turnkey Meta-policy-compliant templates.

## Double Opt-In Activation & 6 Tools

All `6` flow and CRM tools live in the `ig.dm` toolset and **remain hidden and disabled unless BOTH `--enable-ig-dm` AND `--enable-ig-autodm` are passed** (alongside `--tools=instagram`, `--tools=all`, or `--toolsets=...,ig.dm`):

| Tool | Class | Purpose |
|---|---|---|
| `ig_dm_flow_set` | `write` | Create or update a versioned multi-step DM flow DAG (defaults to `enabled: false`, `hourly_cap` default `200`, max `700`; supports `dry_run`) |
| `ig_dm_flow_list` | `read` | List flows, active versions, triggers, session counters, and hourly caps for the current principal |
| `ig_dm_flow_simulate` | `local` | Pure dry-run simulation of a flow DAG over mock events (`comment`, `dm`, `quick_reply`, `postback`, `resume`) with `0` Meta and `0` outbox HTTP calls |
| `ig_dm_flow_delete` | `destructive` | Permanently delete a flow definition and cancel active sessions after human-only confirmation (supports `dry_run`) |
| `crm_leads_list` | `read` | List encrypted CRM contacts with tag/email/consent filters as masked JSON or formula-safe CSV (`include_email: true` emits an audit event) |
| `crm_lead_delete` | `destructive` | Atomically execute GDPR Right-to-Erasure for a contact after human-only confirmation (supports `dry_run`) |

```sh
# 1. Start the server with double opt-in and Web Studio enabled
threads-instagram-mcp serve --mode=daemon --enable-ig-dm --enable-ig-autodm --enable-web-ui --kek-file="$HOME/.threads-instagram-mcp/kek.key"

# 2. Simulate a flow locally with 0 external Meta or webhook calls
threads-instagram-mcp call ig_dm_flow_simulate \
  --enable-ig-dm --enable-ig-autodm \
  --args='{"trigger_kind":"comment_keyword","entry_node_id":"n1","dag_json":{"nodes":[{"id":"n1","type":"send","text":"Thanks for commenting! Reply YES to get the guide."},{"id":"n2","type":"capture_email","prompt":"What is your best email?","consent_notice":"Reply with your email to consent to receiving the guide.","next_node_id":"n3"},{"id":"n3","type":"tag","action":"add","tags":["lead"],"next_node_id":"n4"},{"id":"n4","type":"webhook_emit","url":"https://hooks.example.com/crm","preset":"n8n"}]},"events":[{"kind":"comment","text":"GUIDE"},{"kind":"dm","text":"YES"},{"kind":"dm","text":"alex@example.com"}]}' \
  --json
```

## 7 DAG Node Primitives & Validation Rules

Flow definitions support `1` to `50` strictly acyclic nodes with immutable version pinning (`dm_flow_versions` so in-flight sessions finish on the exact version they started on) and three trigger kinds (`comment_keyword`, `dm_keyword`, `ice_breaker`):

1. `send`: Sends a DM message (up to `1,000` UTF-8 bytes) with optional `quick_replies`. When `trigger_kind` is `comment_keyword`, the entry node **must** be a plain-text `send` Private Reply with no `quick_replies`.
2. `quick_reply_wait`: Sends a prompt with `1` to `13` Quick Reply buttons (`title <= 20` runes, `payload` prefixed with `tim_qr:`), branching on `buttons[].next_node_id` or `fallback_node_id` (`max_retries <= 2`).
3. `capture_email`: Prompts for an email address with a **mandatory non-empty `consent_notice`**, validates syntax, seals the email into the encrypted CRM, and routes invalid replies via `max_retries <= 2` / `fallback_node_id`.
4. `tag`: Adds or removes contact tags (`action: "add" | "remove"`, `1..64` runes per tag).
5. `delay_in_window`: Pauses a session inside the active 24h window (`delay_seconds` `1..82800`, max `23h` cumulative delay along any DAG path) and schedules a durable `crm.resume` job with a 5-minute pre-expiry safety buffer.
6. `webhook_emit`: Enqueues an encrypted, HMAC-SHA256 signed webhook event into `crm_webhook_outbox` (`https://` URLs without embedded credentials only).
7. `handoff_human`: Terminal node (cannot specify `next_node_id`) that marks the session `handed_off`, creates a `needs_human` inbox item, emits a PII-free `crm.handoff_human` SSE event, and suppresses automated triggers for that contact for `24h`.

## 6-Stage Policy Gate & Structural Ban on Bot `HUMAN_AGENT`

Every outbound message passes through `crm.PolicyGate` before touching the Meta Graph API:

- **Double opt-in & read-only guard**: Requires both `--enable-ig-dm` and `--enable-ig-autodm`; `--readonly` and `--dry-run` halt outbound sends.
- **Per-account write circuit breaker**: Defers sends if `quota.Breaker` is open.
- **Strict 24h / 7d window enforcement**: Initial `comment_keyword` replies enforce Meta's 7-day Private Reply window and transition the session into `awaiting_first_reply`. All follow-up DMs enforce Meta's strict 24-hour standard messaging window (`dmwindow.Evaluate`).
- **Compile-time ban on bot `HUMAN_AGENT`**: `FlowDispatcher` accepts `FlowDMRequest`, which structurally omits any `Tag` field. Even when `--ig-dm-human-agent` is enabled for manual human replies, automated flows can never send `HUMAN_AGENT`.
- **Shared Private Reply claim ledger (`dm_private_reply_claims`)**: Multi-step `dm_flows` and single-step `ig_autodm_rules` share an atomic `(principal_id, account_id, comment_id)` claim table so a comment can never trigger duplicate Private Replies across engines.
- **Pacing & rate limiting**: Durable `dm_account_pacing` enforces `hourly_cap` (`<= 700`, default `200`) and a minimum `5s` gap between sends per account, backed by the per-account `2 req/s` `DMRateLimiter`.

## Envelope-Encrypted CRM, Formula-Safe CSV & GDPR Erasure

- **AES-256-GCM PII sealing**: Contact emails (`email_ct`) and custom fields (`custom_fields_ct`) are sealed with `internal/secrets.Envelope` using per-record AAD (`contact_id`), paired with a blind HMAC-SHA256 email index (`email_hmac`).
- **Masked by default + audited plaintext access**: `crm_leads_list` returns `email_masked` (for example `a***@example.com`) by default; requesting `include_email: true` appends a `crm.leads_accessed` audit record.
- **Formula-safe CSV export**: `crm_leads_list(format="csv")` and Web Studio `GET /api/v1/leads/export.csv` neutralize cells starting with `=`, `+`, `-`, `@`, tab, or CR by prefixing `'`.
- **Atomic GDPR Right-to-Erasure (`crm_lead_delete`)**: Requires human-only confirmation (`destructive`), deletes the contact and tags, scrubs encrypted session variables (`dm_sessions.vars_ct`), cancels and scrubs `crm_webhook_outbox` rows for that contact, and records a PII-free `crm.contact_erased` entry in the hash-chained audit log inside one database transaction.

## HMAC-SHA256 Signed Webhook Outbox, `netguard` SSRF Defense & Presets

The `crm.outbox` worker seals pending payloads with AES-256-GCM, signs deliveries with `HMAC-SHA256`, and retries with exponential backoff (`15s * 2^(attempt-1)` capped at `1h`, up to `8` attempts before moving to `dead_letter` for replay in Web Studio):

| Header | Value |
|---|---|
| `X-TIM-Event-ID` | Unique outbox event ID (for idempotent deduplication at the receiver) |
| `X-TIM-Timestamp` | Unix epoch seconds used in the signature base string |
| `X-TIM-Signature-256` | `sha256=<hex(HMAC-SHA256(secret, timestamp + "." + raw_body))>` |

- **`netguard` SSRF defense**: Outbound webhook delivery uses HTTPS only, allows `0` HTTP redirects, enforces a `10s` timeout and `64 KiB` response cap, and blocks loopback, RFC 1918, link-local, `169.254.169.254`, and DNS rebinding targets.
- **Turnkey presets (`webhook_emit.preset`)**: Choose `generic`, `n8n` (`event_type`, `flow`, `contact`, `fields`), `make` (flat top-level fields), `hubspot` (`properties.email`, `hs_lead_status`, `lifecyclestage`, `tim_*`), or `google_sheets` (`columns` + `spreadsheet_row`).

## Calendar-to-Flow Auto-Binding (`pending_op_id`) & 3 Turnkey Templates

Scheduled Instagram posts can pre-bind a Comment-to-DM flow before the post's `media_id` exists:

- **Pre-publish attachment (`pending_op_id`)**: Pass `pending_op_id` when creating a flow via Web Studio (`POST /api/v1/flows` or the Calendar tab's attach picker) with `trigger_kind: "comment_keyword"` and an empty `trigger_config.media_id`.
- **Automatic binding on `PUBLISHED` (`crm.AutoBinder`)**: When `publish.ScheduledRunner` transitions `pending_op_id` to `PUBLISHED` and mints the real `media_id`, `crm.AutoBinder` runs an atomic, idempotent transaction that writes `media_id` into `trigger_config`, clears `pending_op_id`, sets `enabled = 1`, appends `crm.flow_autobound` to the audit chain, and emits a `flow.autobound` SSE event on `/api/v1/events`. Auto-binding respects `--readonly` and requires double opt-in (`--enable-ig-dm --enable-ig-autodm`).
- **3 one-click compliant templates**: Web Studio ships three Meta-policy-compliant blueprints validated against `crm.ValidateDAG` — **Lead Magnet** (comment trigger -> plain-text Private Reply -> honest *"I Followed!"* Quick Reply -> consented `capture_email` -> `tag` -> asset link -> `n8n`), **Interactive Quiz** (3-way Quick Reply branch -> goal `tag` -> tailored playbook -> `hubspot`), and **VIP Support** (qualification Quick Reply -> `tag` -> terminal `handoff_human` to Studio Inbox). See [Embedded Web Studio](web-studio.md).

```sh
# Inspect encrypted leads (masked by default) or export formula-safe CSV
threads-instagram-mcp call crm_leads_list \
  --enable-ig-dm --enable-ig-autodm \
  --args='{"has_email":true,"consent_only":true,"format":"json"}' \
  --json
```
