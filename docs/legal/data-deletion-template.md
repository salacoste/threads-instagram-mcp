# Data Deletion Instructions Template (Meta App Go-Live)

Meta requires every Live Mode app to configure either a **Data Deletion Instructions URL** or a **Data Deletion Callback URL** under **Meta App Dashboard -> App settings -> Basic -> User data deletion**.

Replace all `EXAMPLE_*` placeholders before publishing.

## 5-Minute Hosting (GitHub Pages)

1. Save the filled-in instructions below as `data-deletion.md` (or `data-deletion.html`) in your GitHub Pages repository.
2. Publish via **Settings -> Pages** (`main` / `/ (root)`).
3. Paste the resulting `https://` URL into **Meta App Dashboard -> App settings -> Basic -> User data deletion -> Data Deletion Instructions URL**.

> [!NOTE]
> `threads-instagram-mcp` stores encrypted OAuth tokens and optional local operational records (operations, webhook inbox rows, hashtag quota cache, and audit logs) inside the operator's own SQLite WAL or PostgreSQL 17 database—not in a shared third-party SaaS cloud. When running in `--mode=remote` for external users, provide both the self-service steps below and a monitored contact address (`EXAMPLE_CONTACT_EMAIL`) for full database row purging.

---

## Copy-Paste Data Deletion Instructions Template

```markdown
# User Data Deletion Instructions for EXAMPLE_APP_NAME

**Operator:** EXAMPLE_ORG_NAME  
**Contact Email:** EXAMPLE_CONTACT_EMAIL  
**Last Updated:** EXAMPLE_EFFECTIVE_DATE

## Option 1: Disconnect Inside Your MCP Workspace

If you have active access to the connected MCP workspace, ask your client to run the `accounts_disconnect` tool (human confirmation required) for your connected Threads or Instagram account. This removes the stored account record and encrypted OAuth credentials from the local or server vault.

## Option 2: Revoke Access Directly via Meta / Instagram / Threads

You can revoke EXAMPLE_APP_NAME's access to your Meta data at any time:

1. **Instagram:** Open Instagram -> **Settings and privacy** -> **Website permissions** -> **Apps and websites**, select **EXAMPLE_APP_NAME**, and click **Remove**.
2. **Threads:** Open Threads -> **Settings** -> **Account** -> **Website permissions**, locate **EXAMPLE_APP_NAME**, and revoke access.
3. **Facebook (Business / Page integrations):** Open Facebook -> **Settings & privacy** -> **Settings** -> **Business integrations**, select **EXAMPLE_APP_NAME**, and click **Remove**.

## Option 3: Request Full Operator Purge (Remote Deployments)

If you connected to a hosted `--mode=remote` instance of EXAMPLE_APP_NAME and want all associated operational records (cached account metadata, webhook inbox events, operation history, and OAuth sessions) permanently deleted from the server's SQLite or PostgreSQL database:

1. Email **EXAMPLE_CONTACT_EMAIL** with the subject line `Data Deletion Request - EXAMPLE_APP_NAME`.
2. Include your Threads or Instagram `@username` (never send passwords or access tokens).
3. We will disconnect the account, delete associated user records from the server vault and database, and confirm completion within 7 business days (or the timeframe required by applicable law).

## Self-Hosted Local Operators

If you run `threads-instagram-mcp` locally (`--mode=local` or `--mode=daemon`), all data resides solely on your own machine:

1. Run `accounts_disconnect` in your MCP client to remove a specific account and its encrypted token.
2. To erase all local state completely, stop the server and delete your local SQLite database file (default `~/.threads-instagram-mcp/data.db`) and KEK file (`~/.threads-instagram-mcp/kek.key`).
```
