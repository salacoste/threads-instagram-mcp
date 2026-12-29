# BYOK External Enrichment Contract (`/v1`) & Companion Architecture

`threads-instagram-mcp` ships with a **neutral, vendor-agnostic `/v1` JSON HTTP adapter** (`intel.byok`) for enterprise and agency operators who hold commercial licenses with external social intelligence providers or internal data warehouses.

> **Core Purity (`R7`):** `threads-instagram-mcp` contains **zero** scraping libraries, **zero** browser-automation dependencies, and **zero** third-party vendor SDKs. All external enrichment runs strictly out-of-core behind an explicit double opt-in and a structural Meta-credential firewall.

## 1. Opt-In Activation & Fail-Closed Flags

The `intel_byok_enrich` tool (`intel.byok` toolset, `ClassRead`) is **unregistered by default** (zero idle MCP context tokens). It is registered and active **only** when ALL four conditions are satisfied:

1. `--enable-intel-byok` is set.
2. `--intel-byok-ack` is set (explicit operator acknowledgement of commercial licensing and compliance responsibility).
3. `--enrichment-provider-url` points to a valid `https://` base URL without embedded credentials, query parameters, or fragments.
4. `--enrichment-provider-allow-hosts` contains a non-empty comma-separated host allowlist matching the provider URL's hostname.

An empty allowlist, missing acknowledgement, or non-matching hostname fails closed at startup.

```sh
# 1. Seal the BYOK provider API key into the encrypted vault (never pass raw keys in argv)
printf '%s\n' "$EXAMPLE_BYOK_API_KEY" | threads-instagram-mcp intel byok set-key --key-stdin --principal=default --db-path=/var/lib/threads-instagram-mcp/state.db

# Or read from an environment variable
threads-instagram-mcp intel byok set-key --key-env=EXAMPLE_BYOK_API_KEY --principal=default --db-path=/var/lib/threads-instagram-mcp/state.db

# 2. Start the MCP server with double opt-in and explicit host allowlist
threads-instagram-mcp serve \
  --mode=local \
  --toolsets=threads.read,threads.write,media,accounts,ops,intel,intel.byok \
  --enable-intel-byok \
  --intel-byok-ack \
  --enrichment-provider-url=https://enrich.example.com \
  --enrichment-provider-allow-hosts=enrich.example.com
```

For local sidecar development in `--mode=local` or `--mode=daemon`, loopback targets (`127.0.0.1`, `::1`, `localhost`) may be enabled explicitly via `--enrichment-provider-allow-loopback`. **Loopback providers are hard-blocked in `--mode=remote`.**

```sh
threads-instagram-mcp serve \
  --mode=local \
  --toolsets=threads.read,threads.write,media,accounts,ops,intel,intel.byok \
  --enable-intel-byok \
  --intel-byok-ack \
  --enrichment-provider-url=http://127.0.0.1:8787 \
  --enrichment-provider-allow-hosts=127.0.0.1 \
  --enrichment-provider-allow-loopback
```

## 2. Security Architecture & Meta-Credential Firewall

The HTTP adapter (`internal/intel/byok_http.go`) enforces strict defense-in-depth boundaries:

- **Structural Meta-Credential Firewall:** `internal/intel/byok_http.go` does not import `internal/meta`, `internal/accounts`, or `internal/secrets`. It accepts only a narrow `BYOKKeyProvider` function backed exclusively by `vault:intel.byok.<principal>`. Connected Meta OAuth tokens, refresh tokens, and Meta Ad Library tokens are type-inaccessible and can never be sent to an external enrichment endpoint.
- **SSRF & DNS-Rebinding Defense (`netguard`):** Every outbound call uses `internal/netguard` with `AllowHTTP: false` (except explicit local loopback outside `--mode=remote`), `MaxRedirects: 0` (all `3xx` redirects fail closed), `Timeout: 15s`, `MaxBytes: 2 MiB`, and dial-time IP validation blocking RFC 1918 private ranges (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`), link-local, CGNAT, and cloud metadata endpoints (`169.254.169.254`, `fd00:ec2::254`).
- **Prompt-Injection Containment & Sanitization:** Every response strips HTML tags (including `<script>` and `<style>` blocks), caps `biography <= 512 bytes`, `caption <= 4096 bytes`, and short text fields `<= 256 bytes` on UTF-8 rune boundaries, wraps all free-text fields in `untrusted` (`source: "byok_enrichment"`) + `<untrusted-content>` tags, and attaches a mandatory `compliance_notice`.
- **Explicit Snapshot Provenance:** When `save_snapshot_watchlist_id` is passed to `intel_byok_enrich`, the normalized snapshot persisted to `competitor_snapshots` is explicitly tagged with `"source": "byok_enrichment"`.

## 3. Neutral `/v1` HTTP JSON Contract

All endpoints accept `POST` requests with `Content-Type: application/json`, `Accept: application/json`, and optional `Authorization: Bearer <vault:intel.byok.<principal>>`. Responses must return HTTP `200 OK` with `Content-Type: application/json` and body size `<= 2 MiB`. HTTP redirects (`3xx`) are rejected.

### `POST /v1/profile/lookup`

Request:

```json
{
  "platform": "instagram",
  "handle": "example_creator"
}
```

Response (`200 OK`):

```json
{
  "platform": "instagram",
  "handle": "example_creator",
  "external_id": "ext_98765",
  "name": "Example Creator",
  "biography": "Creator economy benchmarks and production workflows.",
  "website": "https://example.com",
  "profile_picture_url": "https://cdn.example.com/avatar.jpg",
  "followers_count": 48200,
  "follows_count": 310,
  "media_count": 214,
  "verified": true,
  "category": "Digital Creator",
  "engagement_rate": 0.042,
  "captured_at": "2026-12-29T18:00:00Z"
}
```

### `POST /v1/posts/recent`

Request:

```json
{
  "platform": "instagram",
  "handle": "example_creator",
  "limit": 10,
  "cursor": ""
}
```

Response (`200 OK`):

```json
{
  "platform": "instagram",
  "handle": "example_creator",
  "posts": [
    {
      "id": "post_101",
      "platform": "instagram",
      "author_username": "example_creator",
      "media_type": "REELS",
      "media_product_type": "REELS",
      "caption": "Three lessons from editing 100 short-form videos.",
      "permalink": "https://example.com/p/101",
      "timestamp": "2026-12-28T15:30:00Z",
      "like_count": 1820,
      "comments_count": 94,
      "views_count": 41200
    }
  ],
  "next_cursor": "cursor_page_2"
}
```

### `POST /v1/topic/search`

Request:

```json
{
  "platform": "threads",
  "query": "creator workflow",
  "limit": 10,
  "cursor": ""
}
```

Response (`200 OK`):

```json
{
  "platform": "threads",
  "query": "creator workflow",
  "posts": [
    {
      "id": "th_501",
      "platform": "threads",
      "author_username": "example_author",
      "media_type": "TEXT",
      "caption": "Our weekly batch filming checklist for multi-channel creators.",
      "permalink": "https://example.com/t/501",
      "timestamp": "2026-12-29T11:00:00Z",
      "like_count": 215,
      "replies_count": 32,
      "reposts_count": 18,
      "quotes_count": 7
    }
  ],
  "next_cursor": ""
}
```

## 4. OpenAPI 3.1 Specification

The complete neutral `/v1` OpenAPI schema for companion implementations:

```yaml
openapi: 3.1.0
info:
  title: threads-instagram-mcp BYOK Enrichment Contract
  version: "1.0.0"
servers:
  - url: https://enrich.example.com
security:
  - bearerAuth: []
paths:
  /v1/profile/lookup:
    post:
      operationId: lookupProfile
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              required: [platform, handle]
              properties:
                platform: { type: string, enum: [instagram, threads] }
                handle: { type: string, pattern: "^[a-z0-9._]{1,30}$" }
      responses:
        "200":
          description: Normalized profile DTO
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/EnrichedProfile"
  /v1/posts/recent:
    post:
      operationId: listRecentPosts
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              required: [platform, handle]
              properties:
                platform: { type: string, enum: [instagram, threads] }
                handle: { type: string, pattern: "^[a-z0-9._]{1,30}$" }
                limit: { type: integer, minimum: 1, maximum: 25, default: 10 }
                cursor: { type: string, maxLength: 512 }
      responses:
        "200":
          description: Normalized recent posts page
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/EnrichedPostsPage"
  /v1/topic/search:
    post:
      operationId: searchTopic
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              required: [platform, query]
              properties:
                platform: { type: string, enum: [instagram, threads] }
                query: { type: string, minLength: 1, maxLength: 200 }
                limit: { type: integer, minimum: 1, maximum: 25, default: 10 }
                cursor: { type: string, maxLength: 512 }
      responses:
        "200":
          description: Normalized topic search posts page
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/EnrichedPostsPage"
components:
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
  schemas:
    EnrichedProfile:
      type: object
      required: [platform, handle]
      properties:
        platform: { type: string, enum: [instagram, threads] }
        handle: { type: string }
        external_id: { type: string }
        name: { type: string, maxLength: 256 }
        biography: { type: string, maxLength: 512 }
        website: { type: string, maxLength: 256 }
        profile_picture_url: { type: string, format: uri }
        followers_count: { type: integer, minimum: 0 }
        follows_count: { type: integer, minimum: 0 }
        media_count: { type: integer, minimum: 0 }
        verified: { type: boolean }
        category: { type: string }
        engagement_rate: { type: number }
        captured_at: { type: string, format: date-time }
    EnrichedPost:
      type: object
      required: [id, platform]
      properties:
        id: { type: string }
        platform: { type: string, enum: [instagram, threads] }
        author_username: { type: string, maxLength: 256 }
        media_type: { type: string }
        media_product_type: { type: string }
        caption: { type: string, maxLength: 4096 }
        permalink: { type: string, format: uri }
        timestamp: { type: string, format: date-time }
        like_count: { type: integer }
        comments_count: { type: integer }
        views_count: { type: integer }
        replies_count: { type: integer }
        reposts_count: { type: integer }
        quotes_count: { type: integer }
    EnrichedPostsPage:
      type: object
      required: [platform, posts]
      properties:
        platform: { type: string, enum: [instagram, threads] }
        handle: { type: string }
        query: { type: string }
        posts:
          type: array
          maxItems: 25
          items:
            $ref: "#/components/schemas/EnrichedPost"
        next_cursor: { type: string }
```

## 5. Companion Repository Architecture (`threads-instagram-mcp-enrichment-byok`)

Out-of-core vendor integrations live in a separate companion repository (`threads-instagram-mcp-enrichment-byok`) so core `threads-instagram-mcp` remains dependency-minimal and Meta App Review clean. A companion service can be deployed in two topologies:

1. **HTTP `/v1` Sidecar Mode:** Runs behind TLS (or loopback in `--mode=local` / `--mode=daemon`) implementing the three `/v1` endpoints above. `threads-instagram-mcp` invokes it through `intel_byok_enrich` and can persist normalized snapshots into `competitor_snapshots` (`source = "byok_enrichment"`).
2. **Standalone MCP Server Mode:** Runs as an independent MCP server registered alongside `threads-instagram-mcp` in the MCP host client (Claude Desktop, Cursor, VS Code, Codex), sharing zero credentials or process state with Meta OAuth tokens.

```text
+-----------------------------------+        HTTPS POST /v1/*        +-----------------------------------------+
|      threads-instagram-mcp        | -----------------------------> | threads-instagram-mcp-enrichment-byok   |
|  - Meta OAuth vault (isolated)    |  Bearer vault:intel.byok.<id>  |  - Operator's licensed upstream client  |
|  - intel_byok_enrich (netguard)   | <----------------------------- |  - Normalizes to neutral /v1 JSON DTOs  |
|  - competitor_snapshots (tagged)  |   <= 2 MiB JSON, 0 redirects   |  - Zero access to Meta OAuth tokens     |
+-----------------------------------+                                +-----------------------------------------+
```

## 6. Compliance Disclaimer

Operators enabling `--enable-intel-byok` and `--intel-byok-ack` are solely responsible for ensuring that any external enrichment provider they connect complies with applicable data-protection laws (GDPR/CCPA), platform terms of service, and commercial licensing agreements. `threads-instagram-mcp` does not endorse, bundle, or operate any third-party enrichment provider.
