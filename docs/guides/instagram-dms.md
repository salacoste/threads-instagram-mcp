# Instagram Direct Messages Guide

Review status: Pending owner policy review (draft 2026-12-28)

This guide explains how to configure Instagram Direct Messaging (`ig.dm` toolset: `ig_dm_list_threads`, `ig_dm_get_thread`, `ig_dm_send`, and `ig_private_reply`) and stay compliant with Meta's Instagram Messaging API policies.

Instagram Direct Messaging is opt-in and disabled by default. Enable it explicitly when starting the server:

```sh
threads-instagram-mcp serve --enable-ig-dm
```

<a id="advanced-access"></a>
## Advanced Access

Before non-tester Instagram Business or Creator accounts can read or send Direct Messages through your Meta app, the app must complete Meta App Review and obtain **Advanced Access** for the messaging permission matching your authentication profile:

- **Instagram Login (`ig_login`)**: `instagram_business_manage_messages`
- **Facebook Login for Business (`fb_login_page`) and Unified System User (`unified`)**: `instagram_manage_messages`

While the app is in Development Mode or holds only Standard Access, messaging calls are restricted to app roles (Admins, Developers, and Testers). Follow the turnkey [Meta App Review & Go-Live Playbook](../meta-app-review.md) (plus the [Privacy Policy Template](../legal/privacy-policy-template.md) and [Data Deletion Template](../legal/data-deletion-template.md)) to submit your permissions and screencast. See also [Meta Instagram Messaging API](https://developers.facebook.com/docs/instagram-platform/instagram-api-with-instagram-login/messaging-api) and [Meta App Review](https://developers.facebook.com/docs/resp-plat-initiatives/individual-processes/app-review).

Unverified: Confirm whether Meta requires an additional Business Verification step for your app category before granting Advanced Access to `instagram_business_manage_messages`.

<a id="allow-access-to-messages"></a>
## Allow access to messages

Even when your OAuth token has the messaging permission, each connected Instagram account must enable third-party message access in the Instagram mobile app:

1. Open the Instagram app on the account.
2. Go to **Settings and privacy** -> **Messages and story replies** -> **Message controls**.
3. Turn on **Allow access to messages** (under Connected tools).

If this toggle is off, Meta returns error code `200` and the server maps it to `missing_scope` with `details.reason = "ig_messages_access_disabled"`. See [Meta Instagram Messaging Prerequisites](https://developers.facebook.com/docs/instagram-platform/instagram-api-with-instagram-login/messaging-api#before-you-start).

<a id="messaging-window"></a>
## Messaging window

Meta enforces a customer-initiated **24-hour standard messaging window** for Instagram Direct Messages:

- You may only send a DM to a user who has previously sent an inbound message to your Instagram account. Cold outreach to users who never messaged first is forbidden.
- Inside 24 hours from the user's most recent inbound message (`now < last_user_message_at + 24h`), the server sends a standard `RESPONSE` message without a tag.
- The server evaluates the window twice: once at prepare time (before creating an operation or asking for confirmation) and again immediately before calling `POST /{ig-user-id}/messages` after human approval, because the window can close while waiting for approval.
- Scheduled DMs (`schedule_at`) are rejected with `invalid_argument`.

See [Meta Messaging Policy & 24-Hour Window](https://developers.facebook.com/docs/messenger-platform/instagram/features/send-message).

Unverified: The server enforces a 1,000-character limit per DM text (`invalid_argument` on `details.field = "text"`); verify Meta's current UTF-8 character limit in live testing.

### Private Reply (Comment-to-DM, 7-day window)

`ig_private_reply` sends a private DM directly to the author of a public Instagram comment (`POST /{dmBase}/messages` with `{ recipient: { comment_id }, message: { text } }`):

- **Gated by `--enable-ig-dm`**: `ig_private_reply` is hidden from `tools/list` unless `--enable-ig-dm` is active.
- **7-day comment window**: Before asking for human confirmation, the server fetches the target comment and verifies `now - comment.Timestamp <= 7 days`. Older comments fail fast with `policy_violation` (`details.reason = "private_reply_window_closed"`).
- **Text limit, `dry_run`, and rate limits**: Enforces a 1,000 UTF-8 byte message limit, supports `dry_run: true`, requires human confirmation (`ClassWrite`), and shares the per-account 2 sends/s DM rate limiter.

<a id="human-agent"></a>
## HUMAN_AGENT tag

Meta's **Human Agent** (`HUMAN_AGENT`) message tag extends the reply window from 24 hours to **7 days** (`now < last_user_message_at + 7d`) for human customer-support follow-ups that cannot be resolved within 24 hours.

- Your Meta app must be explicitly approved for the Human Agent permission before using this tag.
- Automated bots must **not** use `HUMAN_AGENT` to bypass the 24-hour window; replies sent with `HUMAN_AGENT` must involve a human agent.
- In this server, `HUMAN_AGENT` is disabled by default. Only enable it after Meta approves the permission:

```sh
threads-instagram-mcp serve --enable-ig-dm --ig-dm-human-agent
```

You can also enable it in YAML config via `ig_dm.human_agent_enabled: true`. See [Meta Human Agent Tag](https://developers.facebook.com/docs/messenger-platform/send-messages/message-tags#human-agent).

Unverified: Confirm Meta's current App Review process and eligibility requirements for the `HUMAN_AGENT` tag on Instagram Login (`graph.instagram.com`) versus Facebook Login (`graph.facebook.com`).

<a id="bot-disclosure"></a>
## Bot disclosure

When `ig_dm_send` is used with an AI assistant or automated workflow, you must clearly disclose to recipients that an automated assistant or bot is involved in the conversation, and provide a clear path to reach a human if needed.

- `server_diagnostics` emits the `ig_dm_bot_disclosure` warning whenever `--enable-ig-dm` is active as a reminder of this obligation.
- Every `ig_dm_send` call requires explicit human confirmation (via MRTR, elicitation, approval link, or local confirmation code) showing the recipient, the untrusted last user message, the exact reply text, and the reply window closing time before anything is sent.

See [Meta Platform Terms](https://developers.facebook.com/terms) and [Meta Messenger/Instagram Automation Policies](https://developers.facebook.com/docs/messenger-platform/policy/policy-overview).

Unverified: Review jurisdiction-specific bot disclosure laws (for example, EU AI Act transparency rules or California SB 1001) applicable to your business before enabling automated replies.

<a id="rate-limits"></a>
## Rate limits

Meta limits Instagram Messaging API sends per account. This server applies a client-side per-account sliding-window rate limiter of **at most 2 sends per second** per Instagram account:

- Bursts above 2 sends/s wait cleanly for the next open slot instead of failing immediately.
- If the per-account send queue wait would exceed 30 seconds, the operation fails with `unavailable` (`retryable: true`).
- If an HTTP send attempt has an ambiguous network outcome (timeout or connection drop), the operation enters `OUTCOME_UNKNOWN` and the Reconciler inspects the thread for the exact outbound text rather than blindly re-sending.

See [Meta Instagram API Rate Limits](https://developers.facebook.com/docs/graph-api/overview/rate-limiting).

Unverified: Confirm whether Meta applies additional per-recipient or daily messaging tier caps for your specific Instagram account size.

<a id="troubleshooting"></a>
## Troubleshooting

| Error / Reason | Cause | Fix |
|---|---|---|
| `no_user_message` (`policy_violation`) | The recipient has not sent an inbound message to your account, or no prior user message exists in the thread. | Do not initiate cold DMs. Wait until the user sends a message to your Instagram account, then reply. |
| `outside_24h_window` (`policy_violation`) | More than 24 hours have passed since the user's last inbound message and `human_agent: true` was not requested. | Wait for the user to send a new message, or (if your app has Meta Human Agent approval and `--ig-dm-human-agent` is enabled) retry with `human_agent: true` within 7 days. |
| `outside_human_agent_window` (`policy_violation`) | More than 7 days have passed since the user's last inbound message, so even the `HUMAN_AGENT` window is closed. | Wait for the user to send a new message before replying. |
| `private_reply_window_closed` (`policy_violation`) | The target comment for `ig_private_reply` is older than Meta's 7-day private reply window. | Use `ig_reply_comment` to post a public comment reply instead. |
| `human_agent_not_enabled` (`policy_violation`) | The request passed `human_agent: true`, but `ig_dm.human_agent_enabled` is `false`. | Obtain Meta Human Agent approval first, then restart with `--ig-dm-human-agent` (or set `ig_dm.human_agent_enabled: true`). |
| `ig_messages_access_disabled` (`missing_scope`) | The Instagram account has **Allow access to messages** turned off in the Instagram mobile app. | Enable **Allow access to messages** under Instagram **Settings -> Messages and story replies -> Message controls** and retry. |
