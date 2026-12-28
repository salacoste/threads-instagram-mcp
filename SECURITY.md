# Security Policy

## Supported Versions

| Version | Supported |
| --- | --- |
| `1.x` | Yes |
| `< 1.0` | No |

## Reporting a Vulnerability

Please **do not** open a public GitHub issue for security vulnerabilities.

Instead, report vulnerabilities privately through GitHub Security Advisories:

- **GitHub Security Advisories:** <https://github.com/salacoste/threads-instagram-mcp/security/advisories/new>

When reporting, please include:

- A clear description of the vulnerability and its potential impact.
- Step-by-step reproduction instructions or a minimal proof of concept.
- The affected version, deployment mode (`local`, `local-daemon`, or `remote`), and database backend (`sqlite` or `postgres`).

We aim to acknowledge reports within 3 business days and coordinate a fix and advisory before public disclosure.

## Security Architecture Highlights

- **Zero plaintext tokens at rest:** Meta OAuth tokens, app secrets, and internal keys are envelope-encrypted with AES-256-GCM using a 256-bit Key Encryption Key (KEK) stored in the OS keyring, `THREADS_INSTAGRAM_MCP_KEK`, or a `0600` `--kek-file`. Tokens are never accepted via `--token` CLI flags.
- **Mandatory human-in-the-loop confirmation:** Every write or destructive operation passes through explicit confirmation channels (`mrtr`, `elicitation`, `approval_link`, `tool_code`, or `scheduled`) with peppered approval code hashes; `--readonly` disables all write and destructive tools.
- **Secret redaction & SSRF guards:** All outbound media URLs are validated against private/loopback ranges before fetch, and logs/errors/tool results are scrubbed via the secret registry.
- **Fail-closed daemon & remote modes:** `local-daemon` binds strictly to loopback with `Host`/`Origin`/Bearer validation; `remote` requires `https://` `--public-url`, a configured KEK, and OAuth 2.1 + PKCE.
- **Tamper-evident audit log:** Audit events are hash-chained and append-only at the database trigger level (`audit verify`).
