# Многошаговые сценарии Instagram DM, шифрованная CRM и подписанный Outbox вебхуков

*Read in English: [dm-flows-crm.md](dm-flows-crm.md)*

`threads-instagram-mcp` (`v1.6.0`) предоставляет политико-безопасный многошаговый конечный автомат (FSM) лид-генерации в Instagram DM, CRM контактов с конвертным шифрованием и атомарным GDPR-удалением, транзакционный outbox вебхуков с подписью HMAC-SHA256 (`EPIC-34`, `6` инструментов в `ig.dm`), автопривязку сценариев к календарю (`pending_op_id`) и 3 готовых комплаентных шаблона.

## Активация по двойному opt-in и 6 инструментов

Все `6` инструментов сценариев и CRM входят в набор `ig.dm` и **скрыты и заблокированы, пока не переданы ОБА флага `--enable-ig-dm` И `--enable-ig-autodm`** (вместе с `--tools=instagram`, `--tools=all` или `--toolsets=...,ig.dm`):

| Инструмент | Класс | Назначение |
|---|---|---|
| `ig_dm_flow_set` | `write` | Создать или обновить версионированный DAG-сценарий DM (по умолчанию `enabled: false`, `hourly_cap` `200`, макс. `700`; поддерживает `dry_run`) |
| `ig_dm_flow_list` | `read` | Список сценариев, текущих версий, триггеров, счётчиков сессий и часовых лимитов текущего принципала |
| `ig_dm_flow_simulate` | `local` | Чистая dry-run симуляция DAG-сценария на тестовых событиях (`comment`, `dm`, `quick_reply`, `postback`, `resume`) с `0` запросов к Meta и `0` HTTP-запросов outbox |
| `ig_dm_flow_delete` | `destructive` | Необратимое удаление сценария и отмена активных сессий после подтверждения только человеком (поддерживает `dry_run`) |
| `crm_leads_list` | `read` | Список шифрованных контактов CRM с фильтрами по тегам/email/согласию в виде маскированного JSON или безопасного CSV (`include_email: true` записывает событие аудита) |
| `crm_lead_delete` | `destructive` | Атомарное выполнение права на забвение (GDPR Right-to-Erasure) после подтверждения только человеком (поддерживает `dry_run`) |

```sh
# 1. Start the server with double opt-in and Web Studio enabled
threads-instagram-mcp serve --mode=daemon --enable-ig-dm --enable-ig-autodm --enable-web-ui --kek-file="$HOME/.threads-instagram-mcp/kek.key"

# 2. Simulate a flow locally with 0 external Meta or webhook calls
threads-instagram-mcp call ig_dm_flow_simulate \
  --enable-ig-dm --enable-ig-autodm \
  --args='{"trigger_kind":"comment_keyword","entry_node_id":"n1","dag_json":{"nodes":[{"id":"n1","type":"send","text":"Thanks for commenting! Reply YES to get the guide."},{"id":"n2","type":"capture_email","prompt":"What is your best email?","consent_notice":"Reply with your email to consent to receiving the guide.","next_node_id":"n3"},{"id":"n3","type":"tag","action":"add","tags":["lead"],"next_node_id":"n4"},{"id":"n4","type":"webhook_emit","url":"https://hooks.example.com/crm","preset":"n8n"}]},"events":[{"kind":"comment","text":"GUIDE"},{"kind":"dm","text":"YES"},{"kind":"dm","text":"alex@example.com"}]}' \
  --json
```

## 7 примитивов DAG-узлов и правила валидации

Сценарии поддерживают от `1` до `50` строго ацикличных узлов с неизменяемой привязкой версий (`dm_flow_versions`, чтобы активные сессии завершались на той же версии, с которой начались) и тремя типами триггеров (`comment_keyword`, `dm_keyword`, `ice_breaker`):

1. `send`: Отправляет DM-сообщение (до `1,000` байт UTF-8) с опциональными `quick_replies`. При `trigger_kind: "comment_keyword"` стартовый узел **обязан** быть текстовым `send` Private Reply без `quick_replies`.
2. `quick_reply_wait`: Отправляет вопрос с `1..13` кнопками Quick Reply (`title <= 20` рун, `payload` с префиксом `tim_qr:`) и маршрутизацией по `buttons[].next_node_id` или `fallback_node_id` (`max_retries <= 2`).
3. `capture_email`: Запрашивает email с **обязательным непустым полем `consent_notice`**, проверяет синтаксис адреса, зашифровывает email в CRM и обрабатывает ошибки через `max_retries <= 2` / `fallback_node_id`.
4. `tag`: Добавляет или удаляет теги контакта (`action: "add" | "remove"`, `1..64` рун на тег).
5. `delay_in_window`: Приостанавливает сессию внутри активного 24-часового окна (`delay_seconds` `1..82800`, суммарно не более `23h` на любом пути DAG) и ставит задачу `crm.resume` с 5-минутным запасом до закрытия окна.
6. `webhook_emit`: Помещает зашифрованное и подписанное HMAC-SHA256 событие в `crm_webhook_outbox` (разрешены только `https://` URL без учётных данных в URL).
7. `handoff_human`: Терминальный узел (без `next_node_id`), переводящий сессию в `handed_off`, создающий задачу `needs_human` во входящих, отправляющий SSE-событие `crm.handoff_human` без PII и подавляющий авто-триггеры для контакта на `24h`.

## 6-ступенчатый PolicyGate и структурный запрет `HUMAN_AGENT` для ботов

Каждое исходящее сообщение проходит через `crm.PolicyGate` до обращения к Meta Graph API:

- **Двойной opt-in и режим чтения**: Требуются оба флага `--enable-ig-dm` и `--enable-ig-autodm`; `--readonly` и `--dry-run` останавливают отправку.
- **Предохранитель записи аккаунта**: Приостанавливает отправку, если разомкнут `quota.Breaker`.
- **Строгий контроль окон 24ч и 7д**: Первичные ответы на комментарии (`comment_keyword`) проверяют 7-дневное окно Private Reply и переводят сессию в `awaiting_first_reply`. Все последующие DM строго проверяют стандартное 24-часовое окно (`dmwindow.Evaluate`).
- **Запрет тега `HUMAN_AGENT` на уровне типов**: `FlowDispatcher` принимает `FlowDMRequest`, в котором структурно отсутствует поле `Tag`. Даже при включённом `--ig-dm-human-agent` для ручных ответов оператора автоматические сценарии физически не могут отправить `HUMAN_AGENT`.
- **Общий реестр блокировки Private Reply (`dm_private_reply_claims`)**: Многошаговые `dm_flows` и одношаговые `ig_autodm_rules` используют общую атомарную таблицу `(principal_id, account_id, comment_id)`, исключая дублирование Private Reply на один комментарий.
- **Темп отправки и rate limit**: Таблица `dm_account_pacing` контролирует `hourly_cap` (`<= 700`, по умолчанию `200`) и минимальную паузу `5s` между отправками на аккаунт поверх `2 req/s` в `DMRateLimiter`.

## CRM с конвертным шифрованием, безопасный CSV и GDPR-удаление

- **Шифрование PII алгоритмом AES-256-GCM**: Email (`email_ct`) и пользовательские поля (`custom_fields_ct`) шифруются через `internal/secrets.Envelope` с привязкой AAD к `contact_id`, а слепой поиск использует `email_hmac` (HMAC-SHA256).
- **Маскирование по умолчанию и аудит чтения**: `crm_leads_list` по умолчанию возвращает `email_masked` (например, `a***@example.com`); запрос с `include_email: true` записывает событие `crm.leads_accessed` в журнал аудита.
- **Защита CSV от инъекции формул**: `crm_leads_list(format="csv")` и маршрут Web Studio `GET /api/v1/leads/export.csv` экранируют значения, начинающиеся с `=`, `+`, `-`, `@`, табуляции или CR, добавляя ведущий апостроф `'`.
- **Атомарное GDPR-удаление (`crm_lead_delete`)**: Требует подтверждения только человеком (`destructive`), в одной транзакции удаляет контакт и теги, очищает зашифрованные переменные сессий (`dm_sessions.vars_ct`), отменяет и очищает строки `crm_webhook_outbox` контакта и добавляет запись `crm.contact_erased` без PII в цепочку аудита.

## Подписанный Outbox вебхуков (HMAC-SHA256), защита SSRF (`netguard`) и пресеты

Воркер `crm.outbox` шифрует полезную нагрузку в AES-256-GCM, подписывает запросы через `HMAC-SHA256` и повторяет попытки с экспоненциальной задержкой (`15s * 2^(attempt-1)` до `1h`, максимум `8` попыток до перехода в `dead_letter` с возможностью повтора в Web Studio):

| Заголовок | Значение |
|---|---|
| `X-TIM-Event-ID` | Уникальный ID события outbox для идемпотентной дедупликации на стороне получателя |
| `X-TIM-Timestamp` | Unix-время в секундах, участвующее в строке подписи |
| `X-TIM-Signature-256` | `sha256=<hex(HMAC-SHA256(secret, timestamp + "." + raw_body))>` |

- **Защита SSRF (`netguard`)**: Исходящие вебхуки разрешают только HTTPS, запрещают редиректы (`0`), ограничивают таймаут (`10s`) и размер ответа (`64 KiB`), а также блокируют loopback, RFC 1918, link-local, `169.254.169.254` и DNS-rebinding.
- **Готовые пресеты (`webhook_emit.preset`)**: Поддерживаются `generic`, `n8n` (`event_type`, `flow`, `contact`, `fields`), `make` (плоский JSON), `hubspot` (`properties.email`, `hs_lead_status`, `lifecyclestage`, `tim_*`) и `google_sheets` (`columns` + `spreadsheet_row`).

## Автопривязка сценария из календаря (`pending_op_id`) и 3 готовых шаблона

Запланированные публикации Instagram могут заранее привязать сценарий Comment-to-DM ещё до появления `media_id` поста:

- **Привязка до публикации (`pending_op_id`)**: Передайте `pending_op_id` при создании сценария через Web Studio (`POST /api/v1/flows` или диалог привязки в календаре) с `trigger_kind: "comment_keyword"` и пустым `trigger_config.media_id`.
- **Автоматическая привязка при `PUBLISHED` (`crm.AutoBinder`)**: Когда `publish.ScheduledRunner` переводит `pending_op_id` в статус `PUBLISHED` и получает реальный `media_id`, `crm.AutoBinder` в атомарной идемпотентной транзакции записывает `media_id` в `trigger_config`, очищает `pending_op_id`, устанавливает `enabled = 1`, добавляет запись `crm.flow_autobound` в журнал аудита и отправляет SSE-событие `flow.autobound` в `/api/v1/events`. Автопривязка учитывает `--readonly` и требует двойной opt-in (`--enable-ig-dm --enable-ig-autodm`).
- **3 готовых комплаентных шаблона в 1 клик**: В Web Studio встроены три сценария, проверенных через `crm.ValidateDAG`: **Lead Magnet** (триггер комментария -> текстовый Private Reply -> честный Quick Reply *"I Followed!"* -> `capture_email` с согласием -> `tag` -> ссылка на гайд -> `n8n`), **Interactive Quiz** (3-ветвевой Quick Reply -> тег цели -> персональный гайд -> `hubspot`) и **VIP Support** (квалификация по срокам -> `tag` -> терминальный `handoff_human` в Studio Inbox). Подробнее см. в [Встроенном Web Studio](web-studio.ru.md).

```sh
# Inspect encrypted leads (masked by default) or export formula-safe CSV
threads-instagram-mcp call crm_leads_list \
  --enable-ig-dm --enable-ig-autodm \
  --args='{"has_email":true,"consent_only":true,"format":"json"}' \
  --json
```
