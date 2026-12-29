# Конкурентная аналитика через официальные API и Swipe-File (`intel`)

*Read in English: [competitor-intel.md](competitor-intel.md)*

В `threads-instagram-mcp` (`v1.4.0`) добавлен opt-in набор инструментов `intel` (`6` инструментов, `EPIC-33`) для продольного бенчмаркинга конкурентов и R3-чистого swipe-file на базе официального Meta oEmbed с мостом в локальные черновики.

## Opt-in набор `intel` (6 инструментов `read` / `local`)

Набор `intel` исключён из стартового профиля по умолчанию (`27` инструментов) и включается через `--tools=read`, `--tools=creator`, `--tools=all` или `--toolsets=...,intel`. Все `6` инструментов относятся к классам `ClassRead` или `ClassLocal` (ноль записей в Meta), поэтому работают при `--readonly` и `--dry-run`:

| Инструмент | Класс | Запросы к Meta API | Назначение |
|---|---|---|---|
| `intel_watchlist_manage` | `local` | 0 | Добавление, пауза, возобновление, удаление (с каскадной очисткой снимков) и список до `25` активных вотчлистов (`cadence_hours` `6..168`) |
| `intel_watchlist_sync` | `local` | Официальное API | Синхронизация одного или всех активных вотчлистов с учётом квот (поддерживает `dry_run`) |
| `intel_watchlist_benchmark` | `read` | 0 | Расчёт темпа роста, частоты постинга, микса форматов, вовлечённости, выбросов `>= 2.0x` от медианы и сравнения с `benchmark_account` (`7`/`30`/`90` дней) |
| `intel_oembed_lookup` | `read` | Официальный oEmbed | Получение метаданных для разрешённых HTTPS-URL `instagram.com`, `threads.net` и `threads.com` с `omitscript=true` и отбрасыванием HTML |
| `intel_inspiration_manage` | `local` | Опциональный oEmbed | Сохранение, тегирование/закрепление и удаление карточек swipe-file с безопасным fallback `oembed_enriched=false` |
| `intel_inspiration_list` | `read` | 0 | Фильтрация и пагинация карточек swipe-file (`platform`, `tag`, `pinned`, `format: "json" | "compact"`) |

```sh
threads-instagram-mcp serve --mode=local --tools=creator
threads-instagram-mcp call intel_watchlist_manage --toolsets=intel --args='{"action":"add","platform":"threads","target_username":"EXAMPLE_COMPETITOR","cadence_hours":24}' --json
```

## Официальные вотчлисты и неблокирующий `QuotaGuard`

Синхронизация вотчлистов (`intel_watchlist_sync`) использует только официальные конечные точки Meta и соблюдает границы профилей авторизации:

- **Instagram (`ig_business_discovery`)**: требует профиль `fb_login_page` или `unified` (аккаунты `ig_login` не поддерживают Business Discovery и возвращают `unsupported_profile`).
- **Threads (`threads_lookup_profile`)**: запрашивает публичный профиль и недавние посты через официальный Threads discovery.
- **Неблокирующий `QuotaGuard`**: не позволяет фоновому сбору конкурентов исчерпать вашу собственную квоту на публикацию и модерацию:
  - **Instagram**: откладывает синхронизацию на `+15m`, если пиковая нагрузка по заголовкам `X-Business-Use-Case-Usage` или `X-App-Usage` достигает `>= 60%`, либо если сработал `quota.Breaker` аккаунта.
  - **Threads**: откладывает синхронизацию на `+1h`, если скользящий 24-часовой счётчик `profile_lookup` достигает `>= 70%` (`700` из базового лимита `1000` в сутки).

## R3-чистый Meta oEmbed Swipe-File и мост в черновики

`intel_oembed_lookup` и `intel_inspiration_manage` вызывают исключительно официальные oEmbed-точки Meta (`graph.facebook.com` `v22.0` для Instagram и `graph.threads.net` `v1.0` для Threads):

- **Канонизация URL и allowlist хостов**: разрешён только `https://`, запрещены userinfo и IP-литералы, допускаются только официальные домены Instagram/Threads с удалением трекинговых параметров (`?igsh=`, `?utm_*`).
- **Отбрасывание HTML (`omitscript=true`)**: сырой embed HTML никогда не сохраняется и не передаётся LLM; внешние поля (`author_name`, `provider_name`, `title`) оборачиваются в структурированные метаданные `untrusted`.
- **Плавная деградация**: если разрешение `meta_oembed_read` ещё не одобрено в Meta App, `intel_inspiration_manage(action="save", enrich_oembed=true)` всё равно сохранит карточку локально с `oembed_enriched: false` и предупреждением `oembed_warning`.
- **Мост в черновики и ресурс MCP**: передайте `source_inspiration_id` в `draft_save` (набор `drafts`), чтобы превратить любую карточку swipe-file в локальный черновик, или читайте ресурс `threads-instagram-mcp://inspirations`.

```sh
threads-instagram-mcp call intel_inspiration_manage \
  --toolsets=intel \
  --args='{"action":"save","platform":"instagram","url":"https://www.instagram.com/p/EXAMPLE_SHORTCODE/","tags":["hook","carousel"],"pinned":true,"enrich_oembed":true}' \
  --json
```

## Политика хранения 30д/90д и постоянная гарантия `R7` (без скрапинга)

Миграция `0017_competitor_intel.sql` (полный паритет SQLite WAL и PostgreSQL 17) хранит числовые метрики отдельно от недоверенного текста, чтобы очистка сохраняла графики динамики без устаревших чужих текстов:

- **30+ дней — затирание текста**: `PruneRetention` очищает поля `competitor_snapshots.profile_text_json` (`{}`) и `recent_posts_json` (`[]`) старше 30 дней (с отметкой `text_scrubbed_at`), сохраняя `followers_count`, `media_count` и `metrics_json`.
- **90+ дней — удаление снимков**: строки `competitor_snapshots` старше 90 дней удаляются окончательно.
- **Срок хранения карточек и закрепление**: незакреплённые `inspiration_items` удаляются по истечении `expires_at`, а карточки с `pinned: true` хранятся бессрочно до ручного удаления или открепления.
- **Постоянная гарантия `R7`**: `threads-instagram-mcp` никогда не парсит HTML-страницы, не использует headless-браузеры и не обращается к неофициальным API Meta.
