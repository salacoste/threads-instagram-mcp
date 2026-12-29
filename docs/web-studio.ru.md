# Встроенный Web Studio (`--enable-web-ui`)

*Read in English: [web-studio.md](web-studio.md)*

В `threads-instagram-mcp` (`v1.7.0`) встроен опциональный SPA-интерфейс Web Studio без внешних CDN (`--enable-web-ui`) с бескуденциальным демо-режимом `--demo`, переключателем светлой и тёмной темы (`studio_dark.css`), визуальным подтверждением ожидающих операций, удалёнными клиентскими ссылками ревью для агентств, drag-and-drop планированием в календаре, работой с черновиками, выгрузкой PDF медиа-китов в один клик, а при включении `--enable-ig-dm --enable-ig-autodm` — визуальным конструктором DM-сценариев с готовыми шаблонами, автопривязкой к календарю и управлением шифрованной CRM.

## Активация по opt-in и loopback bootstrap

Web Studio **отключён по умолчанию**: без флага `--enable-web-ui` маршруты `/studio` и `/api/v1/*` не монтируются и возвращают `404`.

- **Поддерживаемые режимы**: `--mode=daemon --enable-web-ui` и `--mode=remote --enable-web-ui`.
- **Запрет в stdio-режиме**: `--mode=local --enable-web-ui` завершается ошибкой при запуске, так как режим `stdio` не открывает сетевой сокет.
- **Запуск одной командой**: в режиме демона команда `threads-instagram-mcp studio open` (поддерживает `--host`, `--port`, `--no-open`, `--db`, `--db-path`, `--kek-file`) выпускает одноразовый 256-битный bootstrap-код на `60` секунд и открывает `/studio`, не передавая bearer-токен демона в URL или истории браузера.

```sh
# 1. Start the local HTTP daemon with Web Studio enabled
threads-instagram-mcp serve --mode=daemon --enable-web-ui --bind=127.0.0.1 --port=8765 --kek-file="$HOME/.threads-instagram-mcp/kek.key"

# 2. Mint a single-use 60s bootstrap code and open the Studio in your browser
threads-instagram-mcp studio open --port=8765 --kek-file="$HOME/.threads-instagram-mcp/kek.key"
```

## Визуальная очередь одобрения с инвариантом R5 (`StudioDecider`)

Ожидающие подтверждения операции класса `write` и `destructive` отображаются во входящих одобрениях через `confirm.StudioDecider` (`ChannelWebStudio = "web_studio"`):

- **Соблюдение инварианта R5**: объект `confirm.Approval` создаётся строго внутри пакета `internal/confirm` и никогда не покидает его границы.
- **Блокировка самоподтверждения по Bearer**: решения по одобрению (`POST /api/v1/approvals/{op_id}/decision`) принимаются только при наличии реальной браузерной cookie-сессии человека (`authKindCookie` с непустым `SessionID`) и заголовка `X-CSRF-Token`. Запросы с `Authorization: Bearer` жёстко отклоняются (`human_session_required`).
- **Привязка к дайджесту и фраза удаления**: каждое решение сверяет `ExpectedDigest` с сохранённым `payload_digest` операции. Для класса `ClassDestructive` дополнительно требуется ввод точной фразы `DELETE <ShortOpID>`.

## Drag-and-Drop календарь, черновики и PDF аналитика

- **Drag-and-Drop календарь** (`GET /api/v1/calendar`, `PATCH /api/v1/calendar/items/{id}/reschedule`): единая шкала запланированных задач Meta и черновиков с целевой датой с наложением слотов `analytics_best_time`. Перетаскивание обновляет дату черновика или переносит допустимую запланированную операцию.
- **Студия черновиков** (`GET/POST /api/v1/drafts`, `PUT/DELETE /api/v1/drafts/{id}`, `POST /api/v1/drafts/{id}/lint`, `POST /api/v1/drafts/{id}/promote`): редактирование черновиков Threads/Instagram, детерминированный пре-публикационный линтер (UTF-8 лимиты, хештеги, биграммное сходство Жаккара) и отправка в очередь подтверждения.
- **Аналитика и PDF в 1 клик** (`GET /api/v1/analytics/growth`, `GET /api/v1/analytics/best-time`, `GET /api/v1/analytics/media-kit?format=pdf`, `POST /api/v1/analytics/snapshot`): графики роста, лучшее время публикации и скачивание брендированного PDF медиа-кита в один клик.
- **Поток SSE в реальном времени** (`GET /api/v1/events`): Server-Sent Events для обновлений очереди, задач, входящих и событий CRM (`crm.flow.updated`, `crm.lead.updated`, `crm.lead.erased`, `crm.handoff_human`); соединение принудительно закрывается при выходе или истечении сессии.

## Удалённые клиентские ссылки ревью для агентств (`--mode=remote --enable-web-ui`)

В режиме `--mode=remote --enable-web-ui` агентства могут выпускать временные отзываемые ссылки ревью для внешних клиентов без выдачи полного доступа к Studio или аккаунтам Meta (в `daemon` и других не-remote режимах все маршруты возвращают `404`):

- **Маршруты управления агентством** (требуют браузерную cookie-сессию агентства + `X-CSRF-Token`; Bearer-токены заблокированы): `POST /api/v1/review-links` (до `50` операций `op_ids`, `label`, `allow_approve`, `allow_request_changes`, `expires_in_hours` по умолчанию `72h`, максимум `30d`), `GET /api/v1/review-links` и `DELETE /api/v1/review-links/{id}`.
- **Изолированные клиентские маршруты** (проверяются по токену из URL + двойной cookie `tim_review_csrf` + `X-CSRF-Token` при POST): `GET /studio/review/{token}` (автономный CSP-защищённый интерфейс ревью), `GET /api/v1/review/{token}` (JSON-предпросмотр с маркировкой недоверенного контента и `digest_prefix`) и `POST /studio/review/{token}/decision` (`action: "approve"` с `expected_digest` или `action: "request_changes"` с `note` `<= 2,000` байт).
- **Хранится только SHA-256 `token_hash`**: таблица `studio_review_links` хранит только SHA-256 хэш токена; исходный токен ссылки возвращается один раз при создании и никогда не сохраняется и не выдаётся повторно.
- **Операции `ClassDestructive` навсегда запрещены**: разрушающие операции отклоняются как при создании ссылки (`POST /api/v1/review-links`), так и при попытке клиентского решения (`POST /studio/review/{token}/decision`).
- **R5-одобрение и очищенные заметки о правках**: одобрения клиентов проходят строго через `confirm.StudioDecider` (`ChannelWebStudio`), а заметки `request_changes` очищаются через `obs.RedactJSON` и записываются в `operation_events` без изменения фазы операции.

## Конструктор DM-сценариев (`Flows`), автопривязка в календаре и лиды CRM (`Leads`)

Когда одновременно включены `--enable-web-ui`, `--enable-ig-dm` и `--enable-ig-autodm` (`features.crm_flows: true` в `/api/v1/session`), Web Studio активирует две дополнительные вкладки и группы REST-маршрутов (без этих флагов маршруты возвращают `404`, а вкладки скрыты):

- **Визуальный DAG-конструктор (`Flows`)**: Работает через `GET/POST /api/v1/flows`, `GET/PUT/DELETE /api/v1/flows/{id}`, `POST /api/v1/flows/{id}/validate`, `POST /api/v1/flows/{id}/simulate`, `POST /api/v1/flows/{id}/toggle` и `GET /api/v1/flows/{id}/sessions`. Позволяет собирать до `50` ацикличных узлов из `7` примитивов (`send`, `quick_reply_wait`, `capture_email`, `tag`, `delay_in_window`, `webhook_emit`, `handoff_human`), проверять граф, запускать симуляцию без внешних вызовов, переключать активность сценариев и отслеживать живые сессии с обратным отсчётом 24-часового окна.
- **3 готовых комплаентных шаблона DM-сценариев в 1 клик**: Во вкладке `Flows` и в модальном окне привязки в календаре доступны три готовых шаблона, статически проверенных через `crm.ValidateDAG`: *Lead Magnet* (триггер комментария -> текстовый Private Reply -> честный Quick Reply *"I Followed!"* / *"Just the Guide"* -> `capture_email` с GDPR `consent_notice` -> `tag` -> ссылка на материал -> вебхук `n8n`), *Interactive Quiz* (3-ветвевой Quick Reply -> тег цели -> персональный гайд -> вебхук `hubspot`) и *VIP Support* (квалификация по срокам -> `tag` -> терминальный `handoff_human` в Studio Inbox).
- **Автопривязка сценария из календаря (`pending_op_id`)**: В календаре можно прикрепить новый или шаблонный DM-сценарий к запланированной публикации Instagram через `pending_op_id`. Когда `publish.ScheduledRunner` переводит операцию в `PUBLISHED`, `crm.AutoBinder` атомарно записывает созданный `media_id` в `trigger_config`, очищает `pending_op_id`, активирует сценарий (`enabled = 1`), записывает событие `crm.flow_autobound` и отправляет SSE-событие `flow.autobound`.
- **Таблица лидов CRM и Outbox DLQ (`Leads`)**: Работает через `GET /api/v1/leads`, `GET /api/v1/leads/{contact_id}`, `POST/DELETE /api/v1/leads/{contact_id}/tags`, `GET /api/v1/leads/export.csv`, `DELETE /api/v1/leads/{contact_id}`, `GET /api/v1/outbox/dlq` и `POST /api/v1/outbox/dlq/{id}/replay`. Обеспечивает фильтрацию контактов с маскированными email (`email_masked`), управление тегами, безопасный экспорт CSV (с записью в аудит), повторную отправку доставок из очереди `dead_letter` и GDPR-удаление (требует браузерной cookie-сессии человека + CSRF + подтверждения фразой `DELETE` или `contact_id`; Bearer-токены заблокированы).

```sh
# Start daemon Web Studio with Visual Flow Builder & CRM Leads enabled
threads-instagram-mcp serve --mode=daemon --enable-web-ui --enable-ig-dm --enable-ig-autodm --bind=127.0.0.1 --port=8765 --kek-file="$HOME/.threads-instagram-mcp/kek.key"
```

## Авторизация в daemon и remote и строгая CSP

| Механизм | `--mode=daemon --enable-web-ui` | `--mode=remote --enable-web-ui` |
|---|---|---|
| Сетевой интерфейс | Только loopback (`127.0.0.1` / `localhost` / `::1`) | За HTTPS reverse proxy (`--public-url=https://...`) |
| Вход в браузере | Обмен одноразового `60s` кода -> cookie `tim_studio_sess` (`HttpOnly`, `SameSite=Strict`, TTL `12h`) | OAuth 2.1 сессионная cookie (`authserver.SessionStore`) |
| CSRF и Origin | Защита от DNS-rebinding по `Host` / `Origin` / `Sec-Fetch-Site` + `http.CrossOriginProtection` + `X-CSRF-Token` | Доверенный origin из `--public-url` + `http.CrossOriginProtection` + `X-CSRF-Token` |
| Доступ по Bearer | Опциональное чтение/черновики/аналитика; **решения об одобрении заблокированы** | OAuth Bearer с нужным scope для чтения/черновиков/аналитики; **решения об одобрении заблокированы** |

Каждый HTTP-ответ Web Studio содержит строгий заголовок `Content-Security-Policy` без внешних CDN:

```text
default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data: blob:; connect-src 'self'; font-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'
```

## Бескуденциальный демо-режим (`--demo --enable-web-ui`)

Запустите Web Studio без файла KEK, настройки БД или токенов Meta OAuth с флагом `--demo`:

- **Синтетический набор данных в памяти**: Поднимает эфемерную SQLite-базу в памяти с 2 демо-аккаунтами (`example_studio` в Threads и `example_studio_ig` в Instagram), 3 ожидающими операциями `PREPARED` во входящих одобрениях, 4 реалистичными черновиками (3 запланированных + 1 вне расписания -> 6+ элементов календаря) и 30-дневным рядом аналитики + базовым периодом.
- **Полные интерактивные локальные сценарии**: Работают drag-and-drop перенос в календаре, редактирование и линтинг черновиков, генерация настоящего PDF медиа-кита на чистом Go (`fpdf`), конструктор DM-сценариев и симулятор без внешних вызовов (`features.crm_flows: true`), таблица лидов CRM + DLQ и живые SSE-обновления (`features.demo_mode: true`) с нулём обращений к Meta API и без записи на диск.
- **Инварианты R5 сохраняются**: Браузерная cookie-сессия человека (`tim_studio_sess`) и `X-CSRF-Token` остаются обязательными, а самоподтверждение по Bearer и GDPR-удаление по Bearer по-прежнему блокируются (`403 human_session_required`).
- **Жёсткий запрет в `--mode=remote`**: Запуск с `--demo` в `--mode=remote` отклоняется при старте (`policy_violation`), так как демо-режим предназначен строго для локального демона.

```sh
# Launch zero-credential Web Studio demo (no KEK or Meta tokens required)
threads-instagram-mcp serve --mode=daemon --enable-web-ui --demo --bind=127.0.0.1 --port=8765
```

## Переключатель тёмной темы (`studio_dark.css`)

Web Studio поставляется со стилями тёмной темы без внешних CDN (`studio_dark.css`, `< 4 КБ`) и CSP-безопасным переключателем на Preact (`ThemeToggleButton` в `theme.mjs`):

- **Сохранение выбора и системная тема**: Читает и сохраняет выбор пользователя в `localStorage` под ключом `timcp_studio_theme` (`"light"` или `"dark"`), при отсутствии записи опирается на `prefers-color-scheme: dark` и выставляет `data-theme="dark"` / `"light"` на `<html>`.
- **Высококонтрастная палитра**: Использует поверхности `#16171a` / `#1f2126` / `#2b2e36`, типографику `#f3f4f6` / `#9ca3af` и сохраняет фирменный акцент `#ffdd2d` с тёмным текстом `#1e1e1e`.
