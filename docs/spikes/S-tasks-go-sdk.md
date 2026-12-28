# Spike S-tasks-go-sdk — go-sdk MCP Tasks Support Gate (STORY-19-01)

- **Date:** 2026-12-28
- **Pinned go-sdk version:** `github.com/modelcontextprotocol/go-sdk v1.9.1` (`go.mod`)
- **Upstream tracking issue:** [modelcontextprotocol/go-sdk#626](https://github.com/modelcontextprotocol/go-sdk/issues/626) (`SEP-1686 (experimental): Implement Tasks`)

## Evidence

1. **Issue #626 state:** Still open / experimental in `modelcontextprotocol/go-sdk` (`ROADMAP.md` lists `SEP-1686 (experimental): Implement Tasks (#626)` under experimental features; no released minor closes `#626`).
2. **Public API inspection (`v1.9.1`):**
   - `go doc github.com/modelcontextprotocol/go-sdk/mcp.ServerCapabilities` lists `Experimental`, `Extensions`, `Completions`, `Logging`, `Prompts`, `Resources`, `Tools` — no `Tasks` capability field.
   - `go doc github.com/modelcontextprotocol/go-sdk/mcp.Server` and package `mcp` expose no server-side task creation, status lookup, result retrieval, or cancellation APIs (`CreateTaskResult`, `tasks/get`, `tasks/result`, `tasks/cancel`).
3. **L4 baseline:** Existing dual-era L4 suite (`spec/mcp`) is 100% green on `v1.9.1` (Wave 4 Lock `e1448d0`: 908 frozen tests across 46 packages).

## Pass Criteria Evaluation

| Criterion | Result | Evidence |
|---|---|---|
| **P1:** `#626` closed by a released `go-sdk` minor version | **no** | `#626` remains open/experimental; `v1.9.1` does not include Tasks. |
| **P2:** Full L4 suite green on target version without editing frozen tests | **n/a** | No target minor closing `#626` exists yet (baseline `v1.9.1` is green). |
| **P3:** Public server-side create/get/result/cancel Tasks API available | **no** | Zero public `Task` APIs in `github.com/modelcontextprotocol/go-sdk/mcp v1.9.1`. Per ADR-12 and `STORY-19-01`, the server does not hand-roll Tasks protocol messages. |
| **P4:** Server-controlled task ID mapping or hook | **no** | Depends on P3. |

## Conclusion

- `FR-122 AC1` is **not covered in this release**; existing `op_id` + `operation_get` + `threads-instagram-mcp://operations/{id}` resource semantics remain the canonical async contract (ADR-12).

Decision: defer EPIC-19
