# Meta App Review & Go-Live Playbook

*Читать на русском: [meta-app-review.ru.md](meta-app-review.ru.md)*

This playbook walks operators, solo creators, and agencies through Meta App Review, Business Verification, and Go-Live setup for `threads-instagram-mcp` across **Threads** and all **3 Instagram authentication profiles**. Complete [Meta App Setup](meta-app-setup.md) first if you have not yet created your Meta App.

## 1. Development Mode vs Live Mode (Standard vs Advanced Access)

Meta separates **App Mode** from **Permission Access Level**:

- **Development Mode + Standard Access**: API calls work immediately for users who hold an App Role (**Admin**, **Developer**, or **Tester** / **Threads Tester**). No App Review is required to operate your own test accounts in Development Mode.
- **Live Mode + Standard Access**: Your app is live, yet permissions at **Standard Access** remain restricted to App Role holders and accounts owned by your verified Business Portfolio.
- **Live Mode + Advanced Access**: Required whenever external (non-role) users authorize your app via OAuth, or when calling restricted discovery/messaging endpoints on general public data (such as `threads_profile_discovery`, `threads_keyword_search`, Instagram Public Content Access, `instagram_manage_messages`, `instagram_business_manage_messages`, or `human_agent`).

> [!IMPORTANT]
> If your app uses **Instagram Login (`ig_login`)** or **Facebook Login for Business (`fb_login_page`)** only for accounts inside your own Meta App Roles during private testing, Standard Access is sufficient. Once you onboard external client accounts or unlock public discovery and DM automation in Live Mode, submit the relevant permissions for **Advanced Access**.

## 2. Authentication Profiles (`unified`, `fb_login_page`, `ig_login`, `threads`)

`threads-instagram-mcp` supports four Meta authentication profiles. Choosing the right profile determines which permissions you request in Meta App Review and which tools are available:

| Profile | Meta API Host | Token / Setup | Best For | Key Profile Constraints |
|---|---|---|---|---|
| `threads` | `graph.threads.net` | Threads OAuth (`threads_basic`, ...) | Threads publishing, replies, insights, location search, profile lookup | 90-day data-access grant; `2027-03-22` public 18+ requirement |
| `unified` | `graph.facebook.com` | Business Manager System User Access Token (SUAT) | Agencies & backend operators managing Business Portfolio IG accounts + Pages | Full IG tool support including Business Discovery, Hashtag Search, Branded Content, and DMs |
| `fb_login_page` | `graph.facebook.com` | Facebook Login for Business (`pages_show_list` + Page-linked IG Professional account) | Multi-client OAuth SaaS / `--mode=remote` agencies | Full IG tool support; supports Business Manager `/me/businesses` page discovery (`business_management`) |
| `ig_login` | `graph.instagram.com` | Instagram Login (`instagram_business_*` scopes, IGAA refreshable token) | Creators & apps avoiding Facebook Page linking | `ig_business_discovery`, `ig_search_hashtag`, `ig_get_hashtag_media`, and `is_paid_partnership` / `branded_content_sponsor_ids` return `unsupported_profile`; uses `instagram_business_manage_messages` for DMs |

> [!TIP]
> Configure `--meta-app-secret` (or store `app_secret` in the encrypted vault) so `threads-instagram-mcp` automatically signs every Meta Graph request with HMAC-SHA256 `appsecret_proof`. This satisfies Meta App Dashboard's **Require App Secret** security toggle with zero extra setup.

## 3. Standard vs Advanced Access Permission Matrix

Request only the permissions matching the toolsets and profile you actually enable:

| Feature Area | `threads` Scope | `fb_login_page` / `unified` Scope | `ig_login` Scope | Standard vs Advanced Access Notes | Relevant MCP Tools |
|---|---|---|---|---|---|
| **Profile & Media Read** | `threads_basic` | `instagram_basic`, `pages_show_list` (`fb_login_page`) | `instagram_business_basic` | Standard works for own/role accounts; Advanced required for external OAuth users | `threads_me`, `threads_get_post`, `threads_list_posts`, `ig_me`, `ig_list_media`, `ig_get_media`, `ig_get_quota` |
| **Publishing & Collabs** | `threads_content_publish` | `instagram_content_publish` | `instagram_business_content_publish` | Standard works for role accounts; Advanced required for external users. Paid partnership tags require account-level Branded Content eligibility (`fb_login_page`/`unified` only) | `threads_post`, `threads_post_chain`, `threads_reply`, `threads_repost`, `ig_publish` (incl. Trial Reels, `collaborators`, `user_tags`, `is_ai_generated`, `is_paid_partnership`), `ig_list_collab_invites`, `ig_respond_collab_invite` |
| **Media Deletion** | `threads_delete` | `instagram_manage_contents` (or `instagram_content_publish`) | `instagram_business_manage_contents` | Destructive tools (`threads.delete`, `ig.delete`); human confirmation required (`tool_code` and `scheduled` forbidden) | `threads_delete_post`, `ig_delete_media` |
| **Comments, Replies & Mentions** | `threads_read_replies`, `threads_manage_replies`, `threads_manage_mentions` | `instagram_manage_comments` | `instagram_business_manage_comments` | Standard works for role accounts; Advanced required for external accounts | `threads_list_replies`, `threads_hide_reply`, `threads_unhide_reply`, `threads_list_pending_replies`, `threads_review_pending_reply`, `threads_list_mentions`, `ig_list_comments`, `ig_reply_comment`, `ig_hide_comment`, `ig_delete_comment`, `ig_toggle_comments`, `ig_list_mentions` |
| **Insights & Analytics** | `threads_manage_insights` | `instagram_manage_insights` | `instagram_business_manage_insights` | Standard works for role accounts; Advanced required for external accounts (`views` replaces retired `impressions`/`plays`) | `threads_get_insights`, `ig_get_insights` |
| **Business Discovery & Hashtags** | — | `instagram_basic`, `pages_read_engagement`, **Instagram Public Content Access** | *Unsupported (`unsupported_profile`)* | Business Discovery works with Standard Access on public Professional accounts; Hashtag Search (`ig_search_hashtag`, `ig_get_hashtag_media`, 30 unique tags / 7d) requires **Instagram Public Content Access** Advanced Access in Live Mode | `ig_business_discovery`, `ig_search_hashtag`, `ig_get_hashtag_media` |
| **Business Manager Page Discovery** | — | `business_management` | — | Optional scope allowing `fb_login_page` to enumerate `/me/businesses` owned and client pages | `accounts_connect` |
| **Threads Public Discovery & Locations** | `threads_profile_discovery`, `threads_keyword_search`, `threads_location_tagging` | — | — | `threads_profile_discovery` Standard Access is restricted to test handles; **Advanced Access** unlocks public profiles (`>=100` followers). Unapproved `threads_keyword_search` silently narrows results to self posts | `threads_lookup_profile`, `threads_search`, `threads_search_locations` |
| **Instagram Direct Messages & Private Reply** | — | `instagram_manage_messages` | `instagram_business_manage_messages` | **App Review required** for non-role accounts; mobile toggle **Allow access to messages** must also be on. Must respect 24h DM window and 7d `ig_private_reply` comment-to-DM window | `ig_dm_list_threads`, `ig_dm_get_thread`, `ig_dm_send`, `ig_private_reply` |
| **7-Day Human Support Tag** | — | `human_agent` (with `instagram_manage_messages`) | `human_agent` (with `instagram_business_manage_messages`) | **App Review required**. Must only be used by human agents for support follow-ups (`--ig-dm-human-agent`) | `ig_dm_send` (`human_agent: true`) |

## 4. Agency Architecture: Review Once for All Clients

Agencies and multi-brand operators do **not** need each client to create and review a separate Meta App:

1. **Create and verify one Meta App** under your agency's verified Meta Business Portfolio.
2. **Pass Business Verification and Meta App Review once** for the permissions your service uses (for example `instagram_basic`, `instagram_content_publish`, `instagram_manage_comments`, `instagram_manage_insights`, `pages_show_list`, `business_management`, `instagram_manage_messages`, `threads_basic`, `threads_content_publish`).
3. **Deploy `--mode=remote`** (see [Deployment Modes](modes.md)) or manage Business Portfolio client pages via `unified` / `fb_login_page`.
4. **Onboard clients via OAuth (`accounts_connect`)** without sharing raw passwords or copying plaintext tokens into chat. Clients can revoke access at any time via `accounts_disconnect` or Meta Business Integrations.

## 5. Business Verification & Go-Live Checklist

Complete every item below before submitting App Review or flipping the Meta App switch to **Live**:

1. **Verified Meta Business Portfolio**: Complete **Business Verification** in Meta Business Suite (registered business name, address, domain verification, and matching public website).
2. **Privacy Policy URL**: Host a live `https://` Privacy Policy (see [Privacy Policy Template](legal/privacy-policy-template.md)) in **App settings -> Basic -> Privacy Policy URL**.
3. **Data Deletion Instructions URL**: Host a live `https://` Data Deletion page covering `accounts_disconnect` and Meta integration removal (see [Data Deletion Template](legal/data-deletion-template.md)) in **App settings -> Basic -> User data deletion**.
4. **App Icon, Category & Contact Info**: Upload a 1024x1024 app icon, select an accurate category (e.g., Business / Social Management), and set a monitored App Contact Email.
5. **HTTPS Redirect Callback URI**: Register `https://<public-url>/oauth/meta/callback` in both Threads API and Instagram/Facebook Login settings.
6. **App Secret Proof Enabled**: Pass `--meta-app-secret=EXAMPLE_META_APP_SECRET` (with `--meta-app-id=EXAMPLE_META_APP_ID`) when running the server so every Graph call attaches `appsecret_proof`.
7. **Instagram Messaging Mobile Toggle**: On every test/reviewer IG Professional account, open the Instagram app -> **Settings and privacy -> Messages and story replies -> Message controls** and enable **Allow access to messages**. See [Instagram Direct Messages Guide](guides/instagram-dms.md).
8. **Clear Demo Credentials & Role Setup**: Ensure reviewer test accounts are added as Testers (if testing pre-approval flows) and have existing sample media, comments, and inbound DMs so reviewers can test without hitting empty states.

## 6. 7-Step Screencast Shot List

Meta reviewers reject screencasts that skip login, hide consent, or show unexplained JSON. Record one continuous 2–4 minute 1080p screencast (no cuts hiding auth steps) showing:

1. **OAuth Login & Account Connection**: Show the user initiating `accounts_connect` (or opening the `https://<public-url>/authorize` flow), granting the requested Meta permissions on the official Meta consent screen, and landing cleanly on the callback confirmation.
2. **Server Diagnostics & Connected Profile**: Run `server_diagnostics` and `accounts_list` (or `threads_me` / `ig_me`) to show the connected account, active auth profile, and granted scopes (no tokens or secrets displayed).
3. **Read & Discovery Flow**: Demonstrate reading posts/media (`threads_list_posts`, `ig_list_media`, `ig_list_comments`) and—if requesting discovery scopes—`threads_lookup_profile` or `ig_business_discovery` / `ig_search_hashtag`.
4. **Mandatory Human Confirmation Gate**: Trigger a write action (e.g., `ig_publish` or `threads_post` with `dry_run: true` first, then live) and clearly show the human-only confirmation prompt (`mrtr`, `elicitation`, or `https://<public-url>/approve/<token>` browser screen) displaying the exact post preview before execution.
5. **Live Publish & Verification**: Approve the confirmation prompt, wait for completion, and open the newly published Threads post or Instagram Reel/image permalink directly in the Threads/Instagram UI.
6. **Direct Messages & `ig_private_reply` (if requesting messaging permissions)**: Show an inbound DM in `ig_dm_list_threads` / `ig_dm_get_thread`, send a human-confirmed `ig_dm_send` reply (and/or an `ig_private_reply` to a recent comment <= 7 days old), and display the delivered message inside the Instagram inbox UI.
7. **Account Disconnect & Data Deletion**: Trigger `accounts_disconnect` (confirming the destructive prompt) and show the account removed from `accounts_list`, demonstrating full user-initiated data revocation.

## 7. Ready-to-Paste Meta App Reviewer Submission Template

Copy and customize the template below into the **"Provide verification details"** / **"Tell us how your app uses this permission"** fields in Meta App Review:

```text
App Purpose & Architecture:
EXAMPLE_APP_NAME is a human-in-the-loop social publishing, moderation, analytics, and customer-support workspace powered by threads-instagram-mcp using official Meta Graph APIs only (no scraping or browser automation).

Why Each Requested Permission Is Needed:
1. threads_basic / instagram_basic / instagram_business_basic / pages_show_list:
   Displays connected creator/business profiles, media lists, and publishing quotas inside the user's workspace so the user selects the intended account before drafting or moderating content.
2. threads_content_publish / instagram_content_publish / instagram_business_content_publish:
   Publishes text posts, images, carousels, Reels (including Trial Reels and collaborator tags), and scheduled posts ONLY after the authenticated user explicitly reviews the exact payload preview and clicks Approve on a mandatory confirmation prompt (MRTR, elicitation, or CSRF-protected single-use approval link).
3. threads_manage_replies / instagram_manage_comments / instagram_business_manage_comments:
   Allows human community managers to read comments/replies, hide abusive comments, toggle comment settings, and post approved replies.
4. threads_manage_insights / instagram_manage_insights / instagram_business_manage_insights:
   Retrieves account and media performance metrics (views, reach, engagement, Reels watch time, and audience demographics) for creator reporting.
5. instagram_manage_messages / instagram_business_manage_messages (+ human_agent if requested):
   Enables human operators to view inbound Instagram Direct Messages, verify Meta's 24-hour standard reply window (or 7-day HUMAN_AGENT / Private Reply window), and send human-confirmed replies or comment-to-DM private replies. Automated cold outreach is blocked in software.
6. threads_profile_discovery / threads_keyword_search / Instagram Public Content Access (if requested):
   Enables public professional creator lookup, location tagging, and 30/7d-budgeted hashtag research for campaign planning.

Security & User Control:
- Every write or delete action requires explicit per-operation human approval bound by SHA-256 payload digest; autonomous background posting without prior human approval is impossible.
- OAuth tokens are encrypted at rest with AES-256-GCM and never exposed to users or AI prompts.
- Users can disconnect and purge stored credentials at any time via accounts_disconnect or Meta Business Integrations.

Reviewer Test Steps:
1. Open EXAMPLE_PUBLIC_URL and complete Meta OAuth login with the provided test account (ensure "Allow access to messages" is enabled in Instagram mobile settings if testing DMs).
2. Inspect connected profile and recent posts/comments in the workspace.
3. Trigger a draft publish or comment reply -> review the confirmation preview -> approve -> verify the published item on Threads/Instagram.
4. (If testing DMs) Send an inbound DM or comment from a second test account -> list threads -> approve a reply -> verify delivery in Instagram DM.
5. Trigger accounts_disconnect -> approve -> verify the account and credentials are removed.
```

## 8. Pre-Submission Verification

Before submitting your app for review, verify your server startup flags and run `doctor`:

```sh
threads-instagram-mcp serve \
  --mode=remote \
  --public-url=https://mcp.example.com \
  --kek-file="$HOME/.threads-instagram-mcp/kek.key" \
  --meta-app-id=EXAMPLE_META_APP_ID \
  --meta-app-secret=EXAMPLE_META_APP_SECRET \
  --enable-ig-dm

threads-instagram-mcp doctor --check=all --kek-file="$HOME/.threads-instagram-mcp/kek.key"
```

Review [Confirmation Channels](confirm-channels.md) and [Doctor Reference](doctor.md) if any diagnostic check reports missing scopes or configuration warnings.
