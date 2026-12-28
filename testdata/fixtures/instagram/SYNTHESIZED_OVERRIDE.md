# Instagram Synthesized Fixture Override (Owner Decision)

**Date:** 2026-12-28
**Scope:** Instagram API fixtures under `testdata/fixtures/instagram/` (Waves 4–6)

## Decision

The repository owner explicitly approved proceeding with `using `_origin: synthesized` fixtures` for Instagram API waves (Wave 4 core/publish, Wave 5 comments/insights, and Wave 6 messaging/DM) until live HTTP recordings are captured against a real Instagram professional account.

## Rationale & Guardrails

- All synthesized fixtures must still pass schema, status-code, `_redacted: true`, and live-secret-pattern checks enforced by `metafake/fixtures_test.go`.
- When live recordings are captured, each fixture will be replaced in place with `_origin: "live"` and the redacted transcript metadata.
