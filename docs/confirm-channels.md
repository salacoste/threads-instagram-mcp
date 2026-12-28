# Confirmation Channels

*Читать на русском: [confirm-channels.ru.md](confirm-channels.ru.md)*

Every mutating or destructive MCP tool call passes through `confirm.Gate.Decide` before execution. No `write` or `destructive` operation can execute without a minted `confirm.Approval` bound to `(op_id, payload_digest, principal)`.

## mrtr

- **Clients / eras**: Modern MCP clients negotiating protocol `2026-07-28` with MRTR form capability across `stdio`, `httpStateful`, or `httpStateless`.
- **Where the human approves**: Directly in the MCP client's native confirmation UI (the server sends a read-only preview + `{decision: "approve" | "reject"}` schema and seals `requestState` with HMAC-SHA256).
- **Strength:** Unforgeable human approval. Only the human interacts with the client form, and the model cannot mint `Approval` or forge the HMAC-signed `requestState` bound to `(op_id, payload_digest, principal)`.
- **Allowed classes:** `write`, `destructive`.

## elicitation

- **Clients / eras**: Legacy MCP clients negotiating protocol `2025-11-25` with form elicitation capability over `stdio` or stateful HTTP (`httpStateful`). Legacy clients on stateless HTTP (`httpStateless`) are denied.
- **Where the human approves**: Directly in the MCP client's elicitation form prompt (`decision: approve | reject`).
- **Strength:** Unforgeable human approval. The server verifies the HMAC-signed `requestState` against `(op_id, payload_digest, principal)` before minting `Approval`.
- **Allowed classes:** `write`, `destructive`.

## approval_link

- **Clients / eras**: Clients in `remote` mode (`--mode=remote`) that do not support `mrtr` or `elicitation` inline forms (for example ChatGPT remote connectors or headless HTTP clients).
- **Where the human approves**: In a web browser by opening the single-use `https://<public-url>/approve/<token>` URL returned in the pending response (authenticated against the user's OAuth session and protected by a CSRF token, 15-minute TTL).
- **Strength:** Unforgeable human approval. The 256-bit random token is stored only as its SHA-256 hash, cannot be approved by the model, and consumes atomically on first use.
- **Allowed classes:** `write`, `destructive`.

## tool_code

- **Clients / eras**: Opt-in local fallback (`--mode=local` with `--confirm-tool-code` enabled) for `stdio` clients that lack `mrtr` and `elicitation` form support. Disabled in `daemon` and `remote` modes.
- **Where the human approves**: The server writes a single-use 6-character RFC 4648 base32 code (10-minute TTL, max 5 failed attempts) to `stderr` / local terminal; the human copies that code and gives it to the assistant to submit via `operation_confirm`.
- **Strength:** Protects against accidents, not against a malicious agent. Because the human pastes the code back through the assistant's context and `operation_confirm` is a tool call, a compromised local environment or malicious agent could abuse it; therefore destructive operations are forbidden here.
- **Allowed classes:** `write` only (`destructive` operations are denied).

## scheduled

- **Clients / eras**: Background scheduled executions (`publish_scheduled` jobs) across all modes after an earlier interactive human confirmation.
- **Where the human approves**: At scheduling time during the interactive call (`mrtr`, `elicitation`, `approval_link`, or `tool_code` for `write`), which seals an HMAC-authenticated `ScheduledGrant` (`scheduled_grant`) into the job payload. When the scheduled time arrives, `OpenScheduled` verifies the grant against `(op_id, payload_digest, principal)`.
- **Strength:** Unforgeable deferred capability derived strictly from an earlier human `Approval`, bound to the exact operation digest and principal with a bounded grace window.
- **Allowed classes:** `write` only (`destructive` operations cannot be scheduled and require live interactive confirmation).

## deny

- **Clients / eras**: Any client or mode where no valid confirmation channel applies. Triggers when:
  - A `legacy` (`2025-11-25`) client runs on stateless HTTP (`httpStateless`)
  - A `local` client without `mrtr`/`elicitation` runs without `--confirm-tool-code`
  - A `local-daemon` (`--mode=daemon`) client lacks `mrtr`/`elicitation`
  - A `destructive` operation (`accounts_disconnect`, `threads_delete_post`) is attempted via `tool_code`, `scheduled`, or without a human channel
  - A `scheduled` job lacks a valid `ScheduledGrant`, `requestState` mismatches/expires, or the human chooses `reject`
- **Where the human approves**: Nowhere — the operation is refused (`confirmation_denied` or `confirmation_mismatch`) and never executed.
- **Strength:** Fail-closed refusal. Zero state mutation occurs when confirmation cannot be cryptographically verified.
- **Allowed classes:** none.
