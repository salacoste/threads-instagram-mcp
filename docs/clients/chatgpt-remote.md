# ChatGPT Remote MCP Connector Setup

ChatGPT connects over HTTPS to a server running in `remote` mode (`--mode=remote`), authenticating via OAuth 2.1 with PKCE and Dynamic Client Registration (or CIMD).

## 1. Prerequisites

- A public HTTPS URL pointing to your server (for example `https://mcp.example.com`).
- A Meta App configured with the Threads use case and redirect URI `https://mcp.example.com/oauth/meta/callback` (see [Meta App Setup](../meta-app-setup.md)).
- A 256-bit Key Encryption Key (KEK) stored in a `0600` file or `THREADS_INSTAGRAM_MCP_KEK`.

## 2. Start the server in remote mode

```sh
threads-instagram-mcp serve \
  --mode=remote \
  --public-url=https://mcp.example.com \
  --bind=127.0.0.1 \
  --port=8080 \
  --kek-file=/etc/threads-instagram-mcp/kek.key \
  --meta-app-id=EXAMPLE_META_APP_ID \
  --meta-app-secret=EXAMPLE_META_APP_SECRET
```

Place a TLS-terminating reverse proxy in front of `127.0.0.1:8080` so `https://mcp.example.com` forwards `/mcp`, `/.well-known/*`, `/authorize`, `/token`, `/register`, `/oauth/meta/callback`, and `/approve/*`.

## 3. Connect ChatGPT

1. In ChatGPT, open **Settings -> Connectors** (or **Developer Mode -> Add MCP Server**).
2. Enter the MCP server URL: `https://mcp.example.com/mcp`.
3. Select **OAuth** authentication and complete the sign-in flow:
   - ChatGPT discovers `/.well-known/oauth-protected-resource` and `/.well-known/oauth-authorization-server`.
   - You sign in with your Meta Threads account and grant the requested scopes.
4. Once connected, read tools work immediately. When a write tool runs without inline form support, the server returns an `approval_link` URL (`https://mcp.example.com/approve/...`) to review and approve in your browser.
