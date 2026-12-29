# Бюджет-безопасные радары трендов, официальный Meta Ad Library и управление квотами `intel`

*Read in English: [trend-radar-ad-library.md](trend-radar-ad-library.md)*

В `threads-instagram-mcp` (`v1.5.0`) опциональный набор `intel` расширен с `6` до `10` инструментов (`EPIC-35`): добавлены бюджет-безопасные радары трендов по хештегам Instagram и ключевым словам Threads, поиск по официальному Meta Ad Library, единая сводка квот `intel_quota_status` и диагностика `doctor --check=intel`.

## 4 новых инструмента `intel` (всего 10 в `intel`)

Включайте `intel` через `--tools=read`, `--tools=creator`, `--tools=all` или `--toolsets=...,intel`. Все `4` новых инструмента имеют класс `ClassRead` или `ClassLocal` (ноль записей в Meta), поэтому работают под флагами `--readonly` и `--dry-run`:

| Инструмент | Класс | Запросы к Meta | Назначение |
|---|---|---|---|
| `intel_trend_radar_manage` | `local` | 0 | Добавить, поставить на паузу, возобновить, удалить или просмотреть до `25` активных радаров по хештегам IG (`ig_hashtag`) или ключевым словам Threads (`threads_keyword`) (`poll_interval_hours` `6..168`) |
| `intel_trend_radar` | `read` | При `refresh: true` | Получить или с учётом квот обновить детерминированный отчёт кластеризации без LLM (миксы форматов, хуки в `<untrusted-content>`, сопутствующие хештеги, растущие n-граммы, выбросы) |
| `meta_ad_library_search` | `read` | Официальный `ads_archive` | Запрос `GET https://graph.facebook.com/v22.0/ads_archive` с расчётом `days_active`, полями прозрачности EU/UK DSA, очисткой токенов из URL снимков и обязательным дисклеймером покрытия |
| `intel_quota_status` | `read` | 0 | Единый отчёт запаса квот: бюджет хештегов IG 30/7д (с резервом 5 слотов), загрузка IG BUC, 24ч бакеты Threads, активные вотчлисты/радары, готовность Ad Library и oEmbed |

```sh
# 1. Create a budget-smart Instagram hashtag trend radar (zero Meta API calls)
threads-instagram-mcp call intel_trend_radar_manage \
  --toolsets=intel \
  --args='{"action":"add","platform":"instagram","kind":"ig_hashtag","account":"EXAMPLE_IG_ACCOUNT","query":"#golang","search_mode":"top","poll_interval_hours":24}' \
  --json

# 2. Refresh or read deterministic trend clustering
threads-instagram-mcp call intel_trend_radar \
  --toolsets=intel \
  --args='{"refresh":true,"limit":25,"format":"json"}' \
  --json
```

## Бюджет-безопасные радары трендов и неснижаемый резерв квот

Радары трендов (`intel_trend_radar_manage`, `intel_trend_radar`) не дают фоновому мониторингу исчерпать лимиты ваших интерактивных публикаций и поиска:

- **Резерв 5 слотов для хештегов Instagram (`IntelHashtagReserveFloor = 5`)**: Meta ограничивает поиск по хештегам Instagram лимитом `30` уникальных хештегов за скользящие `7` дней. Фоновые и авто-опросы радаров автоматически откладываются при `remaining <= 5`, гарантируя минимум `5` слотов для ручных вызовов `ig_search_hashtag`. Найденный ID хештега кэшируется в записи радара для повторного использования.
- **Защита по IG BUC/App-Usage (`>= 60%`)**: Если заголовок `X-Business-Use-Case-Usage` или `X-App-Usage` достигает `>= 60%` (или открыт предохранитель записи), опрос радаров Instagram откладывается на `+15m`.
- **Порог 70% для Threads**: Радары `threads_keyword` откладываются на `+1h` при достижении `>= 70%` 24-часовой квоты `keyword_search` (`1,540` из `2,200`), аналогично порогу `70%` (`700` из `1,000`) для `profile_lookup` в вотчлистах.
- **Предупреждения политик и уровня доступа**: Радары Instagram возвращают `ig_top_media_cap_note` (предупреждение о лимите Meta ~200 результатов `top_media` с февраля 2027), а радары Threads — `access_tier_note` (`self_only_suspected`), если ещё не одобрен Advanced Access `threads_keyword_search`.
- **Детерминированная кластеризация без LLM и очистка через 30 дней**: `AnalyzeRadarItems` извлекает распределение форматов, вступительные хуки (`<= 100` рун внутри `<untrusted-content>`), сопутствующие хештеги, растущие 2- и 3-граммы и выбросы (с `save_as_inspiration_id` для `intel_inspiration_manage`). `PruneStaleRadarItems` очищает `last_items_json` старше `30` дней.

## Официальный Meta Ad Library (`meta_ad_library_search`)

Инструмент `meta_ad_library_search` обращается к официальному эндпоинту `GET https://graph.facebook.com/v22.0/ads_archive` со строгими гарантиями безопасности и прозрачности:

- **Выбор токена и очистка `access_token`**: В первую очередь использует запечатанный ключ `vault:meta.ad_library_token` (либо токен подключённого аккаунта `fb_login_page`/`unified`) и удаляет параметры `access_token` и `appsecret_proof` из каждого `ad_snapshot_url` до возврата ответа.
- **Длительность открутки и прозрачность EU/UK DSA**: Вычисляет `days_active` (`now - ad_delivery_start_time`) и `longevity_tier` (`<30d`, `30d+`, `60d+`, `90d+`), а также возвращает `eu_total_reach`, `impressions`, `spend`, `currency` и `age_country_gender_reach_breakdown`, если они предоставлены Meta.
- **Безопасная пагинация и дисклеймер**: Возвращает только непрозрачный курсор `next_cursor` (`after`) без сырых URL `paging.next`, всегда включает `coverage_disclaimer` и оборачивает сторонние тексты объявлений в `<untrusted-content>` (`source: "meta_ad_library"`).

```sh
# Seal a dedicated Meta Ad Library token into the encrypted vault (never pass tokens in argv)
printf '%s\n' 'EXAMPLE_AD_LIBRARY_TOKEN' | threads-instagram-mcp intel ad-library set-token --token-stdin

# Search active Instagram/Threads ads in EU/UK/US markets
threads-instagram-mcp call meta_ad_library_search \
  --toolsets=intel \
  --args='{"ad_reached_countries":["DE","GB","US"],"search_terms":"developer tools","publisher_platforms":["INSTAGRAM","THREADS"],"ad_active_status":"ACTIVE","limit":10}' \
  --json
```

## Единая телеметрия квот (`intel_quota_status`) и `doctor --check=intel`

- **`intel_quota_status`**: Объединяет живое состояние `ig_hashtag_budget` (`used`, `limit`, `remaining`, `reserve_floor: 5`, `auto_poll_budget_available`), `ig_buc_usage`, `threads_keyword_search`, `threads_profile_lookup`, `active_watchlists`, `active_radars`, `ad_library_ready` и `oembed_ready`.
- **`doctor --check=intel`**: Проверяет совместимость профиля авторизации Instagram (`intel_ig_profile_ok` / `intel_ig_profile_unsupported`), наличие токена Meta Ad Library (`intel_ad_library_ok` / `intel_ad_library_missing`) и готовность Meta oEmbed Read (`intel_oembed_ok` / `intel_oembed_missing`). Подробнее см. в [Справочнике Doctor](doctor.ru.md).

```sh
threads-instagram-mcp call intel_quota_status --toolsets=intel --json
threads-instagram-mcp doctor --check=intel --kek-file="$HOME/.threads-instagram-mcp/kek.key" --json
```
