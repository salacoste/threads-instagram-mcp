# Privacy Policy Template (Meta App Go-Live)

This template is designed for operators and agencies deploying `threads-instagram-mcp` (`local`, `daemon`, or `remote`) who need a public **Privacy Policy URL** to switch their Meta App to Live Mode and pass Meta App Review.

Replace all `EXAMPLE_*` placeholders before publishing.

## 5-Minute Hosting (GitHub Pages)

1. Create a public repository (or use an existing static site repo) and save the filled-in policy below as `privacy-policy.md` (or `index.html`).
2. In GitHub: **Settings -> Pages -> Build and deployment**, select **Deploy from a branch** (`main` / `/ (root)`).
3. Wait 1–2 minutes for GitHub Pages to build, then copy the published `https://` URL into **Meta App Dashboard -> App settings -> Basic -> Privacy Policy URL**.

---

## Copy-Paste Privacy Policy Template

```markdown
# Privacy Policy for EXAMPLE_APP_NAME

**Effective Date:** EXAMPLE_EFFECTIVE_DATE  
**Operator / Controller:** EXAMPLE_ORG_NAME  
**Contact Email:** EXAMPLE_CONTACT_EMAIL  
**Service URL:** EXAMPLE_PUBLIC_URL

## 1. Overview

EXAMPLE_APP_NAME connects your authorized Threads and Instagram Professional (Business or Creator) accounts to an MCP (Model Context Protocol) workspace powered by `threads-instagram-mcp` using official Meta Graph APIs (`graph.threads.net`, `graph.instagram.com`, `graph.facebook.com`).

## 2. Data We Access and Process

Depending on the permissions you explicitly grant during Meta OAuth authorization, EXAMPLE_APP_NAME may access:

- **Account & Profile Metadata:** Account IDs, usernames, profile display names, account types, and granted permission scopes.
- **Content & Engagement Data:** Published Threads posts and replies, Instagram media items, captions, comments, tags/mentions, and collaboration invites.
- **Insights & Quotas:** Aggregated account and media analytics metrics and API publishing quota usage.
- **Instagram Direct Messages (Opt-In Only):** When Direct Messaging (`ig.dm`) is explicitly enabled by the operator, conversation thread metadata, reply window timestamps, and message text strictly required to display threads or send human-confirmed replies.
- **Authentication Credentials:** OAuth access tokens (and, where applicable, refresh metadata or webhook event records) needed to execute user-authorized API calls.

## 3. How Data Is Stored and Protected

- **Encrypted Vault Storage:** OAuth tokens and sensitive credentials are encrypted at rest using AES-256-GCM envelope encryption protected by a 256-bit Key Encryption Key (KEK) in the operator's SQLite (WAL mode) or PostgreSQL 17 database.
- **No Plaintext Token Exposure:** Tokens are never exposed in MCP tool arguments, server logs, or AI model outputs.
- **Human-Confirmed Writes:** Publishing, moderation, deletion, and Direct Message replies require explicit human confirmation before any external Meta API mutation occurs.
- **No Unofficial Scraping:** All requests use official Meta Graph API endpoints only.

## 4. Data Sharing and Third-Party Transfers

- We do **not** sell, rent, or trade your personal data, social content, or Direct Messages.
- Data is transmitted only to Meta Platforms, Inc. (to execute actions you initiate) and to the AI/MCP client session you actively connect to the server.

## 5. Data Retention and Deletion

- Account tokens and session bindings remain stored only while your account is connected.
- You can disconnect an account and revoke local credential bindings at any time using the `accounts_disconnect` MCP tool, by removing the app from your Meta/Instagram/Threads account settings, or by following our Data Deletion Instructions at EXAMPLE_DATA_DELETION_URL.
- For additional privacy or deletion requests, contact EXAMPLE_CONTACT_EMAIL.
```
