# Руководство по Instagram Direct Messages

Статус проверки: Ожидает проверки политики владельцем (черновик 2026-12-28)

Это руководство объясняет, как настроить Instagram Direct Messaging (набор инструментов `ig.dm`: `ig_dm_list_threads`, `ig_dm_get_thread`, `ig_dm_send` и `ig_private_reply`) и соблюдать политику Meta Instagram Messaging API.

Instagram Direct Messaging отключён по умолчанию и включается явно при запуске сервера:

```sh
threads-instagram-mcp serve --enable-ig-dm
```

<a id="advanced-access"></a>
## Расширенный доступ (Advanced Access)

Прежде чем аккаунты Instagram Business или Creator, не входящие в роли тестировщиков приложения, смогут читать и отправлять сообщения, приложение Meta должно пройти App Review и получить **Advanced Access** для разрешения, соответствующего профилю авторизации:

- **Instagram Login (`ig_login`)**: `instagram_business_manage_messages`
- **Facebook Login for Business (`fb_login_page`) и Unified System User (`unified`)**: `instagram_manage_messages`

Пока приложение находится в режиме разработки (Development Mode) или имеет только Standard Access, вызовы сообщений доступны только ролям приложения (Admins, Developers, Testers). Используйте подробное руководство [Meta App Review и запуск в Live Mode](../meta-app-review.ru.md) (а также [шаблон политики конфиденциальности](../legal/privacy-policy-template.md) и [шаблон удаления данных](../legal/data-deletion-template.md)) для подготовки заявки и скринкаста. См. также [Meta Instagram Messaging API](https://developers.facebook.com/docs/instagram-platform/instagram-api-with-instagram-login/messaging-api) и [Meta App Review](https://developers.facebook.com/docs/resp-plat-initiatives/individual-processes/app-review).

Unverified: Уточните, требуется ли дополнительная проверка бизнеса (Business Verification) для вашей категории приложения перед получением Advanced Access к `instagram_business_manage_messages`.

<a id="allow-access-to-messages"></a>
## Разрешение доступа к сообщениям (Allow access to messages)

Даже если у OAuth-токена есть разрешение на сообщения, для каждого подключённого аккаунта Instagram необходимо включить доступ сторонних инструментов в мобильном приложении Instagram:

1. Откройте приложение Instagram на нужном аккаунте.
2. Перейдите в **Настройки и конфиденциальность** -> **Сообщения и ответы на истории** -> **Управление сообщениями**.
3. Включите переключатель **Разрешить доступ к сообщениям** (**Allow access to messages** в разделе «Подключённые инструменты»).

Если переключатель выключен, Meta возвращает код ошибки `200`, а сервер преобразует его в `missing_scope` с `details.reason = "ig_messages_access_disabled"`. См. [Meta Instagram Messaging Prerequisites](https://developers.facebook.com/docs/instagram-platform/instagram-api-with-instagram-login/messaging-api#before-you-start).

<a id="messaging-window"></a>
## Окно ответов (Messaging window)

Meta применяет **24-часовое стандартное окно ответов**, инициированное пользователем, для Instagram Direct Messages:

- Отправлять сообщения можно только пользователям, которые ранее написали входящее сообщение вашему аккаунту Instagram. Холодные рассылки пользователям, которые не писали первыми, запрещены.
- В течение 24 часов с последнего входящего сообщения пользователя (`now < last_user_message_at + 24h`) сервер отправляет стандартное сообщение `RESPONSE` без тега.
- Сервер проверяет окно дважды: на этапе подготовки (до создания операции и запроса подтверждения) и повторно непосредственно перед вызовом `POST /{ig-user-id}/messages` после подтверждения человеком, так как окно может закрыться во время ожидания.
- Отложенные DM (`schedule_at`) отклоняются с ошибкой `invalid_argument`.

См. [Meta Messaging Policy & 24-Hour Window](https://developers.facebook.com/docs/messenger-platform/instagram/features/send-message).

Unverified: Сервер применяет ограничение 1 000 символов на текст DM (`invalid_argument` для `details.field = "text"`); проверьте актуальный лимит UTF-8 у Meta на живом API.

### Private Reply (Comment-to-DM, окно 7 дней)

`ig_private_reply` отправляет личный DM напрямую автору публичного комментария в Instagram (`POST /{dmBase}/messages` с `{ recipient: { comment_id }, message: { text } }`):

- **Включается через `--enable-ig-dm`**: `ig_private_reply` скрыт в `tools/list`, если не передан `--enable-ig-dm`.
- **7-дневное окно от комментария**: перед запросом подтверждения сервер получает комментарий и проверяет `now - comment.Timestamp <= 7 дней`. Более старые комментарии отклоняются с `policy_violation` (`details.reason = "private_reply_window_closed"`).
- **Лимит текста, `dry_run` и частота отправки**: действует лимит 1 000 байт UTF-8, поддерживается `dry_run: true`, требуется подтверждение человеком (`ClassWrite`), а отправка проходит через общий ограничитель 2 сообщения/с на аккаунт.

<a id="human-agent"></a>
## Тег HUMAN_AGENT

Тег **Human Agent** (`HUMAN_AGENT`) расширяет окно ответа с 24 часов до **7 дней** (`now < last_user_message_at + 7d`) для ответов живых операторов поддержки, которые нельзя решить в пределах 24 часов.

- Приложение Meta должно получить явное одобрение разрешения Human Agent перед использованием этого тега.
- Автоматизированным ботам **запрещено** использовать `HUMAN_AGENT` для обхода 24-часового окна; ответы с `HUMAN_AGENT` должны выполняться с участием человека.
- В этом сервере `HUMAN_AGENT` отключён по умолчанию. Включайте его только после одобрения Meta:

```sh
threads-instagram-mcp serve --enable-ig-dm --ig-dm-human-agent
```

Также его можно включить в YAML-конфигурации через `ig_dm.human_agent_enabled: true`. См. [Meta Human Agent Tag](https://developers.facebook.com/docs/messenger-platform/send-messages/message-tags#human-agent).

Unverified: Уточните актуальные требования App Review для тега `HUMAN_AGENT` отдельно для Instagram Login (`graph.instagram.com`) и Facebook Login (`graph.facebook.com`).

<a id="bot-disclosure"></a>
## Раскрытие использования бота (Bot disclosure)

При использовании `ig_dm_send` совместно с ИИ-ассистентом или автоматизацией вы обязаны ясно уведомлять получателей о том, что в переписке участвует автоматизированный ассистент или бот, и обеспечивать понятный способ связаться с человеком.

- `server_diagnostics` выводит предупреждение `ig_dm_bot_disclosure` при активном `--enable-ig-dm` как напоминание об этом требовании.
- Каждый вызов `ig_dm_send` требует явного подтверждения человеком (через MRTR, elicitation, ссылку подтверждения или локальный код) с показом получателя, недоверенного последнего сообщения пользователя, точного текста ответа и времени закрытия окна.

См. [Meta Platform Terms](https://developers.facebook.com/terms) и [Meta Messenger/Instagram Automation Policies](https://developers.facebook.com/docs/messenger-platform/policy/policy-overview).

Unverified: Проверьте локальные требования к раскрытию ботов в вашей юрисдикции (например, требования прозрачности EU AI Act или California SB 1001) перед включением автоматических ответов.

<a id="rate-limits"></a>
## Лимиты скорости (Rate limits)

Meta ограничивает частоту отправки сообщений в Instagram Messaging API на аккаунт. Сервер применяет клиентский ограничитель со скользящим окном **не более 2 отправок в секунду** на каждый аккаунт Instagram:

- Всплески выше 2 отправок/с ожидают ближайшего свободного слота вместо немедленного отказа.
- Если ожидание в очереди превысит 30 секунд, операция завершается с ошибкой `unavailable` (`retryable: true`).
- При неоднозначном сетевом исходе (таймаут или обрыв соединения) операция переходит в `OUTCOME_UNKNOWN`, и Reconciler проверяет тред на наличие точного исходящего текста без слепой повторной отправки.

См. [Meta Instagram API Rate Limits](https://developers.facebook.com/docs/graph-api/overview/rate-limiting).

Unverified: Уточните, применяет ли Meta дополнительные дневные лимиты или ограничения на одного получателя в зависимости от размера аккаунта.

<a id="troubleshooting"></a>
## Устранение неполадок (Troubleshooting)

| Ошибка / Причина | Описание | Решение |
|---|---|---|
| `no_user_message` (`policy_violation`) | Получатель ещё не отправлял входящее сообщение вашему аккаунту, либо в треде нет входящих сообщений от пользователя. | Не начинайте холодные переписки. Дождитесь входящего сообщения от пользователя, затем отправьте ответ. |
| `outside_24h_window` (`policy_violation`) | Прошло более 24 часов с последнего входящего сообщения пользователя, а `human_agent: true` не запрошен. | Дождитесь нового сообщения пользователя либо (если у приложения есть одобрение Human Agent и включён `--ig-dm-human-agent`) повторите с `human_agent: true` в пределах 7 дней. |
| `outside_human_agent_window` (`policy_violation`) | Прошло более 7 дней с последнего входящего сообщения пользователя — окно `HUMAN_AGENT` также закрыто. | Дождитесь нового сообщения от пользователя перед отправкой ответа. |
| `private_reply_window_closed` (`policy_violation`) | Целевой комментарий для `ig_private_reply` старше 7-дневного окна Meta. | Используйте `ig_reply_comment` для публичного ответа на комментарий. |
| `human_agent_not_enabled` (`policy_violation`) | В запросе передано `human_agent: true`, но `ig_dm.human_agent_enabled` имеет значение `false`. | Получите одобрение Human Agent у Meta, затем перезапустите сервер с `--ig-dm-human-agent` (или задайте `ig_dm.human_agent_enabled: true`). |
| `ig_messages_access_disabled` (`missing_scope`) | В мобильном приложении Instagram отключён переключатель **Allow access to messages**. | Включите **Allow access to messages** в настройках Instagram (**Настройки -> Сообщения и ответы на истории -> Управление сообщениями**) и повторите запрос. |
