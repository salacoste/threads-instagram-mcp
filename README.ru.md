# threads-instagram-mcp

[![CI](https://github.com/salacoste/threads-instagram-mcp/actions/workflows/ci.yml/badge.svg)](https://github.com/salacoste/threads-instagram-mcp/actions/workflows/ci.yml)
[![Studio QA](https://github.com/salacoste/threads-instagram-mcp/actions/workflows/studio-qa.yml/badge.svg)](https://github.com/salacoste/threads-instagram-mcp/actions/workflows/studio-qa.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Go 1.27](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white)](go.mod)
[![MCP Registry](https://img.shields.io/badge/MCP_Registry-io.github.salacoste%2Fthreads--instagram--mcp-7c3aed)](server.json)
[![Glama MCP Server](https://glama.ai/mcp/servers/salacoste/threads-instagram-mcp/badges/score.svg)](https://glama.ai/mcp/servers/salacoste/threads-instagram-mcp)
[![GitHub Pages](https://img.shields.io/badge/Docs-GitHub_Pages-0ea5e9?logo=githubpages&logoColor=white)](https://salacoste.github.io/threads-instagram-mcp/)

*Read in English: [README.md](README.md) · Сайт: [salacoste.github.io/threads-instagram-mcp](https://salacoste.github.io/threads-instagram-mcp/) ([EN](https://salacoste.github.io/threads-instagram-mcp/en/) · [RU](https://salacoste.github.io/threads-instagram-mcp/ru/) · [ES](https://salacoste.github.io/threads-instagram-mcp/es/) · [PT](https://salacoste.github.io/threads-instagram-mcp/pt/)) · Каталог Glama: [glama.ai/mcp/servers/salacoste/threads-instagram-mcp](https://glama.ai/mcp/servers/salacoste/threads-instagram-mcp)*

<p align="center"><img src="docs/assets/hero-banner.png" alt="Threads &amp; Instagram MCP Server v1.7.2" width="100%"></p>

`threads-instagram-mcp` (`v1.7.2`) — локальный сервер **Model Context Protocol (MCP)** на Go для работы с **Threads** и **Instagram** через **Meta Graph API**. Созданный для **Claude**, **Cursor**, **VS Code**, **Codex** и **ChatGPT**, он включает **91 инструмент MCP** (77 в базовом каталоге + 13 опциональных `ig.dm`: 5 за `--enable-ig-dm` + 8 с двойным opt-in за `--enable-ig-dm --enable-ig-autodm` + 1 опциональный `intel.byok` за `--enable-intel-byok --intel-byok-ack`) в 19 наборах (`27` инструментов при запуске по умолчанию), **12 промптов MCP** (6 базовых + 6 workflow-промптов Wave 10–12) и **9 ресурсов MCP** (+ 2 экспериментальных opt-in ресурса предпросмотра `ui://` через `--enable-mcp-ui`), обеспечивая безопасную публикацию с обязательным подтверждением человеком (опросы Threads `poll_attachment` и GIF `gif_attachment`, Instagram Stories `ig_list_stories` и `ig_get_story_insights`, Trial Reels, коллаборации, `audio_configuration` и атомарный `first_comment` для Reels, 3-фазную подготовку контейнеров по расписанию, прямую загрузку локальных видео через `rupload.facebook.com`, кросс-репост), опциональную подготовку медиа через `ffmpeg`/`ffprobe` (`media.prep` с `--ffmpeg-hwaccel=none|auto` и контакт-листами из 4–6 кадров), конвертацию `PNG/WebP -> JPEG` и брендированные PDF медиа-киты с латиницей и кириллицей (`<config_dir>/media-kit.yaml`, свой TTF-шрифт, опциональный Typst), встроенный Web Studio (`--enable-web-ui` / `studio open`, включая бескуденциальный демо-режим `--demo`, переключатель тёмной темы `studio_dark.css`, удалённые клиентские ссылки ревью для агентств, визуальный конструктор DM-сценариев с 3 комплаентными шаблонами и автопривязкой к календарю, а также таблицу лидов CRM), многошаговую DM-генерацию лидов (FSM), шифрованную CRM с AES-256-GCM и подписанный HMAC-SHA256 outbox вебхуков (`ig.dm`), конкурентную аналитику, oEmbed swipe-file, бюджет-безопасные радары трендов и официальный Meta Ad Library (`intel`), нейтральный адаптер внешнего обогащения BYOK `/v1` (`intel.byok`), локальные черновики и пре-публикационный линтер, единую кросс-платформенную папку входящих и пакетную модерацию, вычисляемую аналитику, профили контекстного окна (`--tools`), компактный вывод `format: "compact"`, CLI-команды `install` / `call`, опциональные Instagram DM (`ig_dm_*`, `ig_dm_set_profile`, `ig_private_reply` и правила Comment-to-DM), stateless HMAC DCR (`--remote-stateless-dcr`) и отзыв семьи refresh-токенов при повторе, `doctor --check=app-review` и `doctor --check=intel` (всего 51 код диагностики), подпись `appsecret_proof` и проверяемый журнал аудита с шифрованием AES-256-GCM, поддержкой SQLite WAL / PostgreSQL 17 и строгими настройками безопасности по умолчанию. Вы также можете изучить инструменты, проверить оценку качества или протестировать сервер онлайн на странице [Glama MCP Server](https://glama.ai/mcp/servers/salacoste/threads-instagram-mcp) и в [MCP Inspector](https://glama.ai/mcp/inspector).

## Возможности

- **91 инструмент (77 в каталоге + 13 опциональных `ig.dm` + 1 опциональный `intel.byok`), 12 промптов и 9 ресурсов MCP (+ 2 opt-in `ui://`)** в 19 наборах ([Индекс для LLM](llms.txt) · [Руководство для агентов](AGENTS.md))
- **Опросы и GIF в Threads + Instagram Stories (`v1.7.0`)**: `threads_post` и `threads_post_chain` поддерживают официальные `poll_attachment` (2–4 варианта, `<= 25` символов каждый) и `gif_attachment` (`TENOR` / `GIPHY`); `ig_list_stories` (`ig.read`) и `ig_get_story_insights` (`insights`, `views`/`reach`/`replies`/`shares`/`navigation`) добавляют полный доступ к активным 24-часовым Stories и их аналитике
- **Бескуденциальный Web Studio `--demo` и тёмная тема (`v1.7.0`, `--enable-web-ui`)**: запустите `threads-instagram-mcp serve --mode=daemon --enable-web-ui --demo` для работы с песочницей в памяти (календарь, одобрения, черновики, аналитика, настоящий PDF медиа-кит на чистом Go, DM-сценарии с симулятором и CRM-лиды) без KEK и токенов Meta (жёстко заблокировано в `--mode=remote`), плюс CSP-безопасный переключатель тёмной темы (`studio_dark.css` / `localStorage` + `prefers-color-scheme`)
- **Контракт внешнего обогащения BYOK (`/v1`, `intel.byok`, +1 opt-in инструмент)**: `intel_byok_enrich` (`--enable-intel-byok --intel-byok-ack --enrichment-provider-url --enrichment-provider-allow-hosts`) + `threads-instagram-mcp intel byok set-key --key-stdin|--key-env` (`vault:intel.byok.<principal>`), нейтральный JSON-контракт `/v1` (`/v1/profile/lookup`, `/v1/posts/recent`, `/v1/topic/search`), структурный файрвол учётных данных Meta, защита SSRF `netguard`, тег `"source": "byok_enrichment"` в снимках и ноль скрапинг-зависимостей в ядре ([Руководство по BYOK-обогащению](docs/byok-enrichment.ru.md))
- **Удалённые клиентские ссылки ревью и автопривязка сценариев к календарю (`v1.6.0`, Web Studio + CRM)**: временные отзываемые ссылки ревью в `--mode=remote --enable-web-ui` (`/api/v1/review-links`, `/studio/review/{token}`, только SHA-256 `token_hash`, запрет `ClassDestructive`, `confirm.StudioDecider` + очищенные заметки о правках), автоматическая привязка `media_id` по `pending_op_id` + SSE `flow.autobound` при `PUBLISHED` и 3 готовых комплаентных шаблона DM-сценариев в 1 клик (*Lead Magnet*, *Interactive Quiz*, *VIP Support*) ([Руководство по Web Studio](docs/web-studio.ru.md))
- **Многошаговые сценарии IG DM, шифрованная CRM и подписанный Outbox вебхуков (`EPIC-34`, +6 инструментов двойного opt-in в `ig.dm`)**: `ig_dm_flow_set`, `ig_dm_flow_list`, `ig_dm_flow_simulate`, `ig_dm_flow_delete`, `crm_leads_list` и `crm_lead_delete` (`--enable-ig-dm --enable-ig-autodm`), `7` примитивов DAG-узлов, строгое 24-часовое окно и структурный запрет `HUMAN_AGENT` для ботов, общий реестр блокировки Private Reply, PII в AES-256-GCM + атомарное GDPR-удаление, безопасный экспорт CSV, outbox вебхуков с подписью HMAC-SHA256 и защитой SSRF `netguard`, пресеты `n8n`/`make`/`hubspot`/`google_sheets`, а также вкладки `Flows` и `Leads` в Web Studio ([Руководство по DM-сценариям и CRM](docs/dm-flows-crm.ru.md))
- **Бюджет-безопасные радары трендов, официальный Meta Ad Library и квоты `intel` (`EPIC-35`, +4 инструмента в `intel`)**: `intel_trend_radar_manage`, `intel_trend_radar` (резерв 5 слотов для хештегов IG + порог 70% для Threads + очистка через 30 дней), `meta_ad_library_search` (`ads_archive`, поля EU/UK DSA, `days_active`, удаление `access_token`, `threads-instagram-mcp intel ad-library set-token`), `intel_quota_status` и `doctor --check=intel` (`6` новых кодов `intel_*`) ([Руководство по радарам и Ad Library](docs/trend-radar-ad-library.ru.md))
- **Подготовка медиа, `PNG/WebP -> JPEG` и PDF медиа-кит (`media.prep` + Phase 2)**: опциональное обнаружение `ffmpeg`/`ffprobe` (`--ffmpeg-path`, `--ffprobe-path`, `--ffmpeg-hwaccel=none|auto` с `h264_videotoolbox` на Apple Silicon / `h264_nvenc` на NVIDIA и автоматическим fallback на `libx264`), `media_prepare_video`, `media_extract_cover` (включая контакт-листы `contact_sheet_count=4..6`), `media_stage(convert_to_jpeg=true)` на чистом Go, настройки бренда по умолчанию в `<config_dir>/media-kit.yaml`, локальный `brand.font_override_path` (`<= 12 МиБ`) и чистый Go `fpdf` или опциональный `--pdf-renderer=typst` (`--typst-path`, изоляция `--root <jobDir>`) ([Руководство по медиа и PDF](docs/media-prep-pdf.ru.md))
- **Встроенный opt-in Web Studio (`EPIC-32`, `--enable-web-ui`)**: SPA без внешних CDN, запускается через `threads-instagram-mcp studio open` (только `daemon` или `remote`), drag-and-drop календарь, визуальная очередь одобрений с инвариантом R5 (`StudioDecider`, блокировка самоподтверждения по Bearer), студия черновиков, визуальный конструктор DM-сценариев (`Flows`), таблица лидов CRM и Outbox DLQ (`Leads`), аналитика с выгрузкой PDF в 1 клик и живой SSE ([Руководство по Web Studio](docs/web-studio.ru.md))
- **Конкурентная аналитика через официальные API и oEmbed Swipe-File (`EPIC-33`, `intel`)**: всего 10 инструментов `read`/`local` (`intel_watchlist_*`, `intel_oembed_lookup`, `intel_inspiration_*`, `intel_trend_radar*`, `meta_ad_library_search`, `intel_quota_status`), неблокирующий `QuotaGuard`, продольные бенчмарки, R3-чистый swipe-file через Meta oEmbed с переходом в `draft_save(source_inspiration_id=...)`, `threads-instagram-mcp://inspirations`, очистка 30д/90д и постоянная гарантия `R7` без скрапинга ([Руководство по intel](docs/competitor-intel.ru.md))
- **Автоматизация IG Business DM и правила Comment-to-DM (`EPIC-30`)**: `ig_dm_set_profile` (Ice Breakers `<= 4`, Persistent Menu `<= 3`), расширенный `ig_dm_send` (`quick_replies`, `reply_to_mid`, `reaction`, SSRF-защищённый `media_attachment`) и движок правил Comment-to-DM с двойным opt-in (`--enable-ig-dm --enable-ig-autodm`, `ig_autodm_rule_set`, `ig_autodm_rule_list`, защита от повторов и дедупликация по пользователю, ротация шаблонов, пауза `>= 5s`)
- **Поиск аудио для Reels и атомарный первый комментарий (`EPIC-30`)**: `ig_search_audio` (`music` / `original_sound`), микширование громкости `audio_configuration` и атомарное добавление `first_comment` в `ig_publish` с прозрачным частичным успехом (`first_comment_id` / `first_comment_error`)
- **Усиление Remote OAuth 2.1, проверка App Review и MCP UI (`EPIC-30`)**: атомарный отзыв семьи refresh-токенов при replay-атаке, stateless HMAC Dynamic Client Registration (`--remote-stateless-dcr`), `doctor --check=app-review` (4 новых кода: `app_review_ok`, `app_review_scope_missing`, `app_review_dm_pending`, `app_review_discovery_pending`) и экспериментальные CSP-изолированные ресурсы предпросмотра `ui://` (`--enable-mcp-ui`)
- **Локальные черновики и банк идей (`EPIC-26`)**: `draft_save` (с детерминированным пре-публикационным линтером и проверкой сходства по биграммному коэффициенту Жаккара), `draft_list`, `draft_delete`, `draft_promote` и ресурс `threads-instagram-mcp://drafts`
- **Единый triage-инбокс и пакетная модерация (`EPIC-27`)**: `inbox_list` (объединяющий сохранённые вебхуки с живыми комментариями и упоминаниями Instagram), `inbox_mark_handled`, `ig_batch_comment_actions` (1–50 операций с динамической эскалацией до `destructive` при наличии `delete`) и `threads_batch_reply_actions`
- **Вычисляемая аналитика и медиа-кит (`EPIC-28`)**: `analytics_snapshot` (с опциональным `--analytics-snapshot-interval-hours`), `analytics_growth_report`, `analytics_best_time` и `analytics_media_kit`
- **Экономия контекстного окна и конвейер публикации (`EPIC-29`)**: профили схем `--tools=<threads|instagram|read|creator|all>`, компактный формат списков `format: "compact"` (на ~68.5% меньше с сохранением экранирования `<untrusted-content>`), CLI-установщик `install <client>` и прямой запуск `call <tool>`, глобальный `--dry-run`, `policy.disabled_actions` (`--disabled-actions`), 3-фазная предзаготовка IG-контейнеров (`--precreate-lead-minutes`) и прямая загрузка локальных видеофайлов через `rupload.facebook.com`
- **Режимы local stdio, локального HTTP-демона и удалённого HTTPS-сервера** ([Режимы работы](docs/modes.ru.md))
- **Обязательное подтверждение человеком** для каждой операции записи и удаления ([Каналы подтверждения](docs/confirm-channels.ru.md))
- **Конвертное шифрование (AES-256-GCM)** токенов и секретов с 256-битным ключом KEK в системном хранилище ключей, переменной окружения или файле с правами `0600`
- **Журнал аудита с цепочкой хэшей** (`audit verify`) и автоматические предохранители записи по аккаунтам (`breaker reset`)
- **Встроенная диагностика** (`doctor`): конфигурация, KEK, SQLite WAL, аккаунты, 90-дневные гранты, правило `2027-03-22`, проверка медиа и `ffmpeg`, квоты, безопасность remote-режима, готовность `app-review` и `intel` (51 проверка, [Справочник doctor](docs/doctor.ru.md))

## Бенчмарк токенов контекстного окна

<p align="center"><img src="site/assets/img/context-economics.png" alt="Context-Window Token Benchmark" width="100%"></p>

Ограничивайте схемы инструментов профилями `--tools=<profile>`, переключайте списки на `format: "compact"` (сокращает выдачу 25 постов с `14,192` байт JSON до `4,470` байт — **на 68.50% меньше** с полным сохранением тегов `<untrusted-content>`) или вызывайте отдельные инструменты из терминала через `threads-instagram-mcp call <tool>` с **0 фоновых MCP-токенов** (замерено через `go test -v ./internal/mcpserver -run TestToolsProfileSchemaCounts`):

| Режим / Профиль `--tools` | Инструментов | Байты схем | Оценка MCP-токенов | Примечание |
|---|---:|---:|---:|---|
| `threads-instagram-mcp call <tool>` | 0 (CLI) | 0 | **0** | Прямой запуск из CLI; интерактивный TTY-контроль для записи |
| `default` (без `--tools` / `--toolsets`) | 27 | 48 284 | ~12 071 | `threads.read,threads.write,media,accounts,ops` (без изменений) |
| `--tools=instagram` | 34 | 45 907 | ~11 476 | Instagram read (вкл. `ig_list_stories`, `ig_search_audio`), write, moderation, delete, insights, ops |
| `--tools=threads` | 33 | 57 330 | ~14 332 | Threads read, write (`poll_attachment`/`gif_attachment`), moderation, delete, media, accounts, ops |
| `--tools=instagram --enable-ig-dm` | 39 | 53 319 | ~13 329 | Instagram + 5 `ig.dm` (+8 `ig_autodm_*`/`ig_dm_flow_*`/`crm_*` с `--enable-ig-autodm` = 47) |
| `--tools=read` | 54 | 87 700 | ~21 925 | Только чтение по Threads, IG (вкл. `ig_list_stories`, `ig_search_audio`), insights (`ig_get_story_insights`), drafts, intel, ops, audit |
| `--tools=creator` | 65 | 110 193 | ~27 548 | Ежедневный профиль автора: Threads + IG (вкл. Stories) + drafts + insights + `media.prep` + `intel` + ops |
| `--tools=all` | 77 | 126 261 | ~31 565 | Весь каталог без опциональных `ig.dm` и `intel.byok` |
| `--tools=all --enable-ig-dm` | 82 | 133 673 | ~33 418 | Каталог + 5 `ig.dm` (`--enable-ig-autodm` -> 90; флаги `intel.byok` -> все **91** инструмент) |
| `format: "compact"` (списки) | — | **-68.50%** | **на ~68.5% меньше** | Табличный TSV-вывод с экранированием `<untrusted-content>` |

## Установка

### npx (Node.js >= 18)

```sh
npx -y threads-instagram-mcp serve --mode=local
```

### Docker

```sh
docker run -i ghcr.io/salacoste/threads-instagram-mcp:1.7.2 serve --mode=local
```

### Homebrew (macOS / Linux)

```sh
brew install salacoste/tap/threads-instagram-mcp
threads-instagram-mcp --version
```

### Пакет MCPB (Claude Desktop)

Скачайте `threads-instagram-mcp_<os>_<arch>.mcpb` со страницы [GitHub Releases](https://github.com/salacoste/threads-instagram-mcp/releases) и откройте файл в Claude Desktop.

### Бинарный файл из GitHub Releases

Скачайте архив для вашей ОС/архитектуры и файл `checksums.txt` со страницы [GitHub Releases](https://github.com/salacoste/threads-instagram-mcp/releases), проверьте SHA-256 сумму, распакуйте `threads-instagram-mcp` и добавьте его в `PATH`.

## Быстрый старт

1. Выполните [Настройку Meta App](docs/meta-app-setup.ru.md), чтобы создать приложение Meta или импортировать долгоживущий токен Threads.
2. Создайте 256-битный KEK и импортируйте токен аккаунта без передачи секретов в аргументах командной строки:

```sh
head -c 32 /dev/urandom | base64 > ~/.threads-instagram-mcp/kek.key
chmod 600 ~/.threads-instagram-mcp/kek.key
printf '%s\n' 'EXAMPLE_THREADS_TOKEN' | threads-instagram-mcp accounts import --platform=threads --kek-file="$HOME/.threads-instagram-mcp/kek.key" --token-stdin --label=EXAMPLE_HANDLE
```

3. Проверьте готовность командой `doctor`:

```sh
threads-instagram-mcp doctor --check=all --kek-file="$HOME/.threads-instagram-mcp/kek.key"
```

4. Настройте клиент автоматически через `install` (или скопируйте из [Конфигураций клиентов](docs/clients.ru.md)), запускайте инструменты напрямую через `call` или стартуйте с профилем `--tools`, а затем пройдите [Чек-лист первого поста](docs/first-post-checklist.ru.md):

```sh
threads-instagram-mcp install cursor --dry-run
threads-instagram-mcp call server_diagnostics --json
threads-instagram-mcp serve --mode=local --tools=creator --dry-run
```

## Промпты MCP (12)

- **Базовые промпты публикации и триажа (6)**: `draft-thread`, `triage-inbox`, `what-worked`, `repurpose-threads-to-ig`, `analytics-report`, `trial-reel-ideation`
- **Workflow-промпты Wave 10–12 (6)**: `competitor_benchmark_audit`, `dm_lead_funnel_blueprint`, `ad_library_creative_teardown`, `sponsor_media_kit_pitch`, `reels_cover_and_hook_review`, `agency_client_approval_batch`

## Руководства

- [Настройка Meta App](docs/meta-app-setup.ru.md) — создание Meta App, приглашение Threads Tester, требуемые scopes, HTTPS redirect URI, локальный туннель и `accounts import`
- [Meta App Review и запуск в Live Mode](docs/meta-app-review.ru.md) — матрица Standard и Advanced Access для `unified`, `fb_login_page` и `ig_login`, агентская модель, Business Verification, сценарий скринкаста из 7 шагов и шаблон для ревьюера
- [Руководство по Instagram Direct Messages](docs/guides/instagram-dms.ru.md) — опциональный `--enable-ig-dm`, 24-часовое окно DM, 7-дневный `ig_private_reply` (comment-to-DM) и тег `HUMAN_AGENT`
- [Юридические шаблоны для Live Mode](docs/legal/privacy-policy-template.md) — политика конфиденциальности и [инструкции по удалению данных](docs/legal/data-deletion-template.md) за 5 минут
- [Чек-лист первого поста](docs/first-post-checklist.ru.md) — пошаговая проверка от установки до первой публикации
- [Конфигурации клиентов](docs/clients.ru.md) — готовые конфиги и CLI-сценарии `install` / `call` для Claude Desktop, Claude Code, Cursor, VS Code, Codex CLI и ChatGPT remote
- [Каналы подтверждения](docs/confirm-channels.ru.md) — `mrtr`, `elicitation`, `approval_link`, `tool_code`, `scheduled` и `deny`
- [Справочник doctor](docs/doctor.ru.md) — все диагностические коды `doctor` и способы исправления
- [Режимы работы](docs/modes.ru.md) — `local`, `local-daemon` и `remote`
- [Подготовка медиа и PDF медиа-кит](docs/media-prep-pdf.ru.md) — опциональный `ffmpeg`/`ffprobe` (`media.prep`, `--ffmpeg-hwaccel=none|auto`, контакт-листы из 4–6 кадров), `media_prepare_video`, `media_extract_cover`, `PNG/WebP -> JPEG` на чистом Go, `<config_dir>/media-kit.yaml`, `brand.font_override_path` и опциональный Typst (`--pdf-renderer=typst`, `--typst-path`)
- [Встроенный Web Studio (`--enable-web-ui`)](docs/web-studio.ru.md) — запуск через `studio open`, бескуденциальный режим `--demo`, тёмная тема (`studio_dark.css`), удалённые клиентские ссылки ревью (`/api/v1/review-links`, `/studio/review/{token}`), drag-and-drop календарь, визуальная очередь одобрений с инвариантом R5 (`StudioDecider`), студия черновиков, конструктор DM-сценариев (`Flows`) + 3 шаблона + автопривязка в календаре (`pending_op_id`), таблица лидов CRM и Outbox DLQ (`Leads`), выгрузка PDF в 1 клик, живой SSE и строгая CSP
- [Многошаговые сценарии IG DM, CRM и подписанный Outbox](docs/dm-flows-crm.ru.md) — `6` инструментов двойного opt-in в `ig.dm`, 7 примитивов DAG-узлов, автопривязка из календаря (`pending_op_id` -> `media_id` + `flow.autobound` SSE), 3 готовых комплаентных шаблона, строгое 24-часовое окно + структурный запрет `HUMAN_AGENT` для ботов, общий реестр блокировки Private Reply, PII в AES-256-GCM + атомарное GDPR-удаление, безопасный CSV и outbox с HMAC-SHA256 (`netguard` SSRF-защита и пресеты `n8n`/`make`/`hubspot`/`google_sheets`)
- [Конкурентная аналитика и Swipe-File (`intel`)](docs/competitor-intel.ru.md) — официальные вотчлисты, неблокирующий `QuotaGuard`, R3-чистый Meta oEmbed swipe-file -> `draft_save(source_inspiration_id=...)`, очистка 30д/90д и постоянная гарантия `R7` без скрапинга
- [Радары трендов, официальный Meta Ad Library и квоты `intel`](docs/trend-radar-ad-library.ru.md) — бюджет-безопасные `intel_trend_radar*` (резерв 5 слотов для хештегов IG + порог 70% для Threads + очистка через 30 дней), `meta_ad_library_search` (`ads_archive`, поля EU/UK DSA, `days_active`, удаление `access_token`, `intel ad-library set-token`), `intel_quota_status` и `doctor --check=intel`
- [Контракт внешнего обогащения BYOK (`/v1`)](docs/byok-enrichment.ru.md) — opt-in `intel_byok_enrich` (`intel.byok`, `--enable-intel-byok --intel-byok-ack`), `intel byok set-key`, нейтральный JSON-контракт `/v1` + спецификация OpenAPI 3.1, структурный файрвол учётных данных Meta, защита SSRF `netguard` и архитектура компаньона
- [Руководство для агентов](AGENTS.md) и [llms.txt](llms.txt) — классы безопасности инструментов, `dry_run`, правила недоверенного контента и полный каталог из 91 инструмента, 12 промптов и 9 ресурсов (+ 2 `ui://`)

## Кратко о безопасности

- **Токены не хранятся в открытом виде**: токены Meta шифруются 256-битным KEK (`OS keyring` -> `THREADS_INSTAGRAM_MCP_KEK` -> файл `--kek-file` с правами `0600`) и никогда не принимаются через флаг `--token`.
- **Запрет скрытой записи**: каждый инструмент класса `write` или `destructive` требует подтверждения человеком; флаг `--readonly` полностью отключает инструменты записи и удаления, глобальный `--dry-run` переводит их в безопасную проверку, а `policy.disabled_actions` (`--disabled-actions`) полностью блокирует указанные инструменты.
- **Защита от SSRF и утечек секретов**: исходящие URL медиафайлов и все логи/ошибки очищаются через реестр секретов; браузерная автоматизация не используется.
- **Жёсткие проверки для daemon и remote**: `daemon` слушает только loopback с проверкой `Host`/`Origin`/Bearer; `remote` требует `https://` в `--public-url`, настроенный KEK и OAuth 2.1 + PKCE.
