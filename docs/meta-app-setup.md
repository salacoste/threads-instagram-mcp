# Meta App Setup Guide

*Читать на русском: [meta-app-setup.ru.md](meta-app-setup.ru.md)*

This guide walks you through creating a Meta App for Threads from scratch, adding yourself as a Threads Tester, selecting the required scopes, configuring an HTTPS redirect URI, and optionally importing a long-lived token manually.

<a id="create-app"></a>
## 1. Create the Meta App and Add Threads

1. Open the [Meta for Developers](https://developers.facebook.com/apps/) dashboard and click **Create App**.
2. Enter an app name (for example `EXAMPLE_MY_THREADS_APP`) and contact email.
3. Under **Use cases**, select **Access the Threads API** (or add the **Threads API** product from the App Dashboard).
4. Open **App settings -> Basic** and copy your **App ID** (`EXAMPLE_META_APP_ID`) and **App secret** (`EXAMPLE_META_APP_SECRET`). Never commit or paste real secrets into prompts or configs.

<a id="threads-tester"></a>
## 2. Add Yourself as a Threads Tester

While your Meta App is in Development mode, only invited Threads Testers can authorize and publish through it:

1. In the Meta App Dashboard, open **App roles -> Roles** (or **Threads API -> Tester management**).
2. Click **Add People**, choose **Threads Tester**, and enter your Threads handle (`@EXAMPLE_HANDLE`).
3. Open the Threads app or [threads.net](https://www.threads.net/), go to **Settings -> Account -> Website permissions -> Invites**, and click **Accept** on the tester invite from your app.

> [!IMPORTANT]
> **90-day grant expiry & 2027-03-22 eligibility rule**
> - Meta Threads data-access grants expire every **90 days** (distinct from 60-day long-lived tokens). `doctor` and `accounts_list` emit `grant_expiring` starting 14 days before expiry and `grant_expired` once expired; reconnect via OAuth to renew.
> - Starting **2027-03-22** (`2027-03-22T00:00:00Z`), Meta requires connected Threads accounts to be **public profiles owned by users 18+** (`rule_2027_public_18plus`).

<a id="scopes"></a>
## 3. Select Required Scopes

In **Use cases -> Access the Threads API -> Customize / Permissions**, enable the scopes required for the toolsets you plan to use. `threads_basic` is always required; the full union across all Threads toolsets is:

| Scope | Required by toolset | Purpose |
|---|---|---|
| `threads_basic` | All toolsets (always required) | Read profile identity (`threads_me`) and basic post metadata |
| `threads_content_publish` | `threads.write` | Publish posts, chains, replies, and reposts (`threads_post`, `threads_post_chain`, `threads_reply`, `threads_repost`) |
| `threads_read_replies` | `threads.read` | Read replies and conversation threads (`threads_list_replies`, `inbox_list`) |
| `threads_keyword_search` | `threads.read` | Search Threads posts by keyword (`threads_search`) |
| `threads_manage_mentions` | `threads.read` | List mentions (`threads_list_mentions`) |
| `threads_manage_replies` | `threads.moderation` | Hide, unhide, and review pending replies (`threads_hide_reply`, `threads_unhide_reply`, `threads_list_pending_replies`, `threads_review_pending_reply`) |
| `threads_manage_insights` | `insights` | Read post and account analytics (`threads_get_insights`) |
| `threads_delete` | `threads.delete` | Delete posts (`threads_delete_post`) |

If you enable only the default toolsets (`accounts,media,ops,threads.read,threads.write`), request at least `threads_basic`, `threads_content_publish`, `threads_read_replies`, `threads_keyword_search`, and `threads_manage_mentions`.

<a id="https-redirect"></a>
## 4. Configure HTTPS Redirect URI

Meta Threads OAuth requires an `https://` redirect URI (no plain `http://` callback URLs):

1. Open **Use cases -> Access the Threads API -> Settings -> Redirect Callback URLs**.
2. In `remote` mode (`--mode=remote --public-url=https://mcp.example.com`), add:

```text
https://mcp.example.com/oauth/meta/callback
```

3. Start the server with your Meta App credentials:

```sh
threads-instagram-mcp serve \
  --mode=remote \
  --public-url=https://mcp.example.com \
  --kek-file="$HOME/.threads-instagram-mcp/kek.key" \
  --meta-app-id=EXAMPLE_META_APP_ID \
  --meta-app-secret=EXAMPLE_META_APP_SECRET
```

<a id="tunnel-for-local"></a>
## 5. Tunnel for Local Mode (Optional OAuth Testing)

If you want to run the OAuth callback flow from a workstation without a public domain, terminate TLS through a temporary HTTPS tunnel pointing to your local port (`8080`) and register that tunnel's `https://.../oauth/meta/callback` URL in the Meta App Dashboard:

```sh
ngrok http 8080
```

Then pass the tunnel's HTTPS base URL as `--public-url=https://EXAMPLE_TUNNEL.ngrok-free.app` when running `serve --mode=remote`. For pure `local` stdio usage without a public HTTPS endpoint, use manual token import in the next step.

<a id="token-import"></a>
## 6. Manual Token Import Fallback (`accounts import`)

In `local` or `daemon` mode (or when OAuth redirect callbacks are unavailable), generate a long-lived Threads user token in the Meta Graph / Threads Token Generator and import it via `stdin` or an environment variable. Never pass raw tokens in command-line flags (`--token` is rejected to avoid leaking secrets via process lists and shell history).

```sh
head -c 32 /dev/urandom | base64 > ~/.threads-instagram-mcp/kek.key
chmod 600 ~/.threads-instagram-mcp/kek.key
printf '%s\n' 'EXAMPLE_THREADS_TOKEN' | threads-instagram-mcp accounts import \
  --platform=threads \
  --kek-file="$HOME/.threads-instagram-mcp/kek.key" \
  --token-stdin \
  --label=EXAMPLE_HANDLE
```

Or read the token from a dedicated environment variable:

```sh
export EXAMPLE_TOKEN_VAR='EXAMPLE_THREADS_TOKEN'
threads-instagram-mcp accounts import \
  --platform=threads \
  --kek-file="$HOME/.threads-instagram-mcp/kek.key" \
  --token-env=EXAMPLE_TOKEN_VAR \
  --label=EXAMPLE_HANDLE
```

Verify the imported account without revealing any secret bytes:

```sh
threads-instagram-mcp accounts list
```
