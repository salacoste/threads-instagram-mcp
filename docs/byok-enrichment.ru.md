# Контракт внешнего обогащения BYOK (`/v1`) и архитектура компаньона

`threads-instagram-mcp` поставляется с **нейтральным, независимым от поставщиков JSON HTTP-адаптером `/v1`** (`intel.byok`) для корпоративных и агентских операторов, имеющих коммерческие лицензии на внешние сервисы социальной аналитики или внутренние хранилища данных.

> **Чистота ядра (`R7`):** `threads-instagram-mcp` содержит **ноль** библиотек для скрапинга, **ноль** зависимостей браузерной автоматизации и **ноль** SDK сторонних вендоров. Всё внешнее обогащение выполняется строго вне ядра за двойным opt-in и структурным файрволом учётных данных Meta.

## 1. Активация Opt-In и флаги Fail-Closed

Инструмент `intel_byok_enrich` (набор инструментов `intel.byok`, класс `ClassRead`) **не регистрируется по умолчанию** (ноль фоновых токенов в контексте MCP). Он регистрируется и работает **только** при одновременном выполнении всех четырёх условий:

1. Указан флаг `--enable-intel-byok`.
2. Указан флаг `--intel-byok-ack` (явное подтверждение оператором коммерческого лицензирования и ответственности за комплаенс).
3. `--enrichment-provider-url` указывает на корректный базовый URL `https://` без встроенных учётных данных, query-параметров и фрагментов.
4. `--enrichment-provider-allow-hosts` содержит непустой список разрешённых хостов через запятую, включающий хост из URL провайдера.

Пустой allowlist, отсутствующее подтверждение или несовпадающий хост приводят к отказу fail-closed при запуске.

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

Для локальной разработки sidecar в режимах `--mode=local` или `--mode=daemon` адреса loopback (`127.0.0.1`, `::1`, `localhost`) можно явно разрешить флагом `--enrichment-provider-allow-loopback`. **В режиме `--mode=remote` loopback-провайдеры жёстко заблокированы.**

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

## 2. Архитектура безопасности и файрвол учётных данных Meta

HTTP-адаптер (`internal/intel/byok_http.go`) обеспечивает строгую многоуровневую защиту:

- **Структурный файрвол учётных данных Meta:** `internal/intel/byok_http.go` не импортирует `internal/meta`, `internal/accounts` или `internal/secrets`. Он принимает только узкую функцию `BYOKKeyProvider`, читающую исключительно `vault:intel.byok.<principal>`. Подключённые OAuth-токены Meta, refresh-токены и токены Meta Ad Library недоступны на уровне типов и никогда не могут быть переданы внешнему провайдеру.
- **Защита от SSRF и DNS-rebinding (`netguard`):** каждый исходящий запрос выполняется через `internal/netguard` с параметрами `AllowHTTP: false` (кроме явного локального loopback вне `--mode=remote`), `MaxRedirects: 0` (все редиректы `3xx` блокируются fail-closed), `Timeout: 15s`, `MaxBytes: 2 MiB` и проверкой IP при подключении, блокирующей приватные сети RFC 1918 (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`), link-local, CGNAT и адреса метаданных облака (`169.254.169.254`, `fd00:ec2::254`).
- **Сдерживание prompt-инъекций и санитизация:** каждый ответ очищается от HTML-тегов (включая блоки `<script>` и `<style>`), ограничивает длину `biography <= 512 bytes`, `caption <= 4096 bytes` и коротких текстовых полей `<= 256 bytes` по границам UTF-8, оборачивает все свободные текстовые поля в `untrusted` (`source: "byok_enrichment"`) + теги `<untrusted-content>` и добавляет обязательное поле `compliance_notice`.
- **Явное происхождение снимков:** при передаче `save_snapshot_watchlist_id` в `intel_byok_enrich` нормализованный снимок в `competitor_snapshots` явно помечается тегом `"source": "byok_enrichment"`.

## 3. Нейтральный HTTP JSON-контракт `/v1`

Все эндпоинты принимают `POST`-запросы с заголовками `Content-Type: application/json`, `Accept: application/json` и опциональным `Authorization: Bearer <vault:intel.byok.<principal>>`. Ответы должны возвращать HTTP `200 OK` с `Content-Type: application/json` и размером тела `<= 2 MiB`. HTTP-редиректы (`3xx`) отклоняются.

### `POST /v1/profile/lookup`

Запрос:

```json
{
  "platform": "instagram",
  "handle": "example_creator"
}
```

Ответ (`200 OK`):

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

Запрос:

```json
{
  "platform": "instagram",
  "handle": "example_creator",
  "limit": 10,
  "cursor": ""
}
```

Ответ (`200 OK`):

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

Запрос:

```json
{
  "platform": "threads",
  "query": "creator workflow",
  "limit": 10,
  "cursor": ""
}
```

Ответ (`200 OK`):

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

## 4. Спецификация OpenAPI 3.1

Полная нейтральная схема OpenAPI `/v1` для реализаций компаньона:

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

## 5. Архитектура репозитория-компаньона (`threads-instagram-mcp-enrichment-byok`)

Внешние интеграции поставщиков выносятся в отдельный репозиторий-компаньон (`threads-instagram-mcp-enrichment-byok`), чтобы ядро `threads-instagram-mcp` оставалось минимальным по зависимостям и готовым к Meta App Review. Сервис-компаньон поддерживает две топологии развёртывания:

1. **Режим HTTP `/v1` Sidecar:** работает за TLS (или на loopback в `--mode=local` / `--mode=daemon`), реализуя три эндпоинта `/v1` выше. `threads-instagram-mcp` вызывает его через `intel_byok_enrich` и может сохранять нормализованные снимки в `competitor_snapshots` (`source = "byok_enrichment"`).
2. **Режим автономного MCP-сервера:** запускается как независимый MCP-сервер рядом с `threads-instagram-mcp` в клиенте MCP (Claude Desktop, Cursor, VS Code, Codex), не разделяя ни учётные данные, ни состояние процесса с OAuth-токенами Meta.

```text
+-----------------------------------+        HTTPS POST /v1/*        +-----------------------------------------+
|      threads-instagram-mcp        | -----------------------------> | threads-instagram-mcp-enrichment-byok   |
|  - Meta OAuth vault (isolated)    |  Bearer vault:intel.byok.<id>  |  - Operator's licensed upstream client  |
|  - intel_byok_enrich (netguard)   | <----------------------------- |  - Normalizes to neutral /v1 JSON DTOs  |
|  - competitor_snapshots (tagged)  |   <= 2 MiB JSON, 0 redirects   |  - Zero access to Meta OAuth tokens     |
+-----------------------------------+                                +-----------------------------------------+
```

## 6. Отказ от ответственности и комплаенс

Операторы, включающие `--enable-intel-byok` и `--intel-byok-ack`, несут полную ответственность за то, чтобы любой подключаемый внешний провайдер обогащения соответствовал применимому законодательству о защите данных (GDPR/CCPA), условиям использования платформ и коммерческим лицензионным соглашениям. `threads-instagram-mcp` не одобряет, не включает в поставку и не эксплуатирует каких-либо сторонних провайдеров обогащения.
