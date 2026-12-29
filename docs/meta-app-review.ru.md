# Руководство по Meta App Review и запуску в Live Mode

*Read in English: [meta-app-review.md](meta-app-review.md)*

Это руководство помогает операторам, авторам и агентствам пройти Meta App Review, Business Verification и перевести приложение `threads-instagram-mcp` в Live Mode для **Threads** и всех **3 профилей авторизации Instagram**. Если вы ещё не создали приложение Meta, начните с [Настройка Meta App](meta-app-setup.ru.md).

## 1. Режим разработки и Live Mode (Standard и Advanced Access)

Meta разделяет **режим приложения (App Mode)** и **уровень доступа разрешений (Access Level)**:

- **Development Mode + Standard Access**: вызовы API сразу работают для пользователей с ролями приложения (**Admin**, **Developer**, **Tester** / **Threads Tester**). Для собственных тестовых аккаунтов в режиме разработки App Review не требуется.
- **Live Mode + Standard Access**: приложение опубликовано, однако разрешения уровня **Standard Access** по-прежнему ограничены пользователями с ролями приложения и аккаунтами вашего подтверждённого Business Portfolio.
- **Live Mode + Advanced Access**: требуется, когда внешние пользователи (без ролей приложения) подключаются через OAuth, либо при обращении к закрытым эндпоинтам поиска и сообщений по общим публичным данным (`threads_profile_discovery`, `threads_keyword_search`, Instagram Public Content Access, `instagram_manage_messages`, `instagram_business_manage_messages`, `human_agent`).

> [!IMPORTANT]
> Если вы используете **Instagram Login (`ig_login`)** или **Facebook Login for Business (`fb_login_page`)** только для аккаунтов из ролей вашего приложения во время приватного тестирования, достаточно Standard Access. Для подключения внешних клиентских аккаунтов, публичного поиска или DM в Live Mode отправьте нужные разрешения на проверку для **Advanced Access**.

## 2. Профили авторизации (`unified`, `fb_login_page`, `ig_login`, `threads`)

`threads-instagram-mcp` поддерживает четыре профиля авторизации Meta. Выбор профиля определяет набор запрашиваемых разрешений в Meta App Review и доступные инструменты:

| Профиль | Хост Meta API | Токен / Настройка | Для чего подходит | Ключевые ограничения профиля |
|---|---|---|---|---|
| `threads` | `graph.threads.net` | Threads OAuth (`threads_basic`, ...) | Публикации, ответы, аналитика, поиск мест и профилей Threads | Срок гранта 90 дней; требование публичного профиля 18+ с `2027-03-22` |
| `unified` | `graph.facebook.com` | System User Access Token (SUAT) из Business Manager | Агентства и серверные операторы, управляющие IG-аккаунтами и Page внутри Business Portfolio | Полная поддержка IG-инструментов: Business Discovery, поиск хэштегов, Branded Content и DM |
| `fb_login_page` | `graph.facebook.com` | Facebook Login for Business (`pages_show_list` + привязанный к Page IG Professional аккаунт) | Мультиклиентский OAuth SaaS / агентства в `--mode=remote` | Полная поддержка IG-инструментов; поиск страниц Business Manager через `/me/businesses` (`business_management`) |
| `ig_login` | `graph.instagram.com` | Instagram Login (`instagram_business_*` scopes, обновляемый IGAA-токен) | Авторы и приложения без привязки к Facebook Page | `ig_business_discovery`, `ig_search_hashtag`, `ig_get_hashtag_media` и `is_paid_partnership` / `branded_content_sponsor_ids` возвращают `unsupported_profile`; для DM используется `instagram_business_manage_messages` |

> [!TIP]
> Передавайте `--meta-app-secret` (или храните `app_secret` в зашифрованном хранилище), чтобы `threads-instagram-mcp` автоматически подписывал каждый запрос к Meta Graph API с помощью HMAC-SHA256 `appsecret_proof`. Это позволяет включить параметр безопасности **Require App Secret** в Meta App Dashboard без дополнительной настройки.

## 3. Матрица разрешений: Standard и Advanced Access

Запрашивайте только те разрешения, которые соответствуют включённым наборам инструментов и вашему профилю:

| Область функций | Scope для `threads` | Scope для `fb_login_page` / `unified` | Scope для `ig_login` | Особенности Standard и Advanced Access | Инструменты MCP |
|---|---|---|---|---|---|
| **Чтение профиля и медиа** | `threads_basic` | `instagram_basic`, `pages_show_list` (`fb_login_page`) | `instagram_business_basic` | Standard работает для своих/тестовых аккаунтов; Advanced нужен для внешних OAuth-пользователей | `threads_me`, `threads_get_post`, `threads_list_posts`, `ig_me`, `ig_list_media`, `ig_get_media`, `ig_get_quota` |
| **Публикация и коллаборации** | `threads_content_publish` | `instagram_content_publish` | `instagram_business_content_publish` | Standard работает для ролей приложения; Advanced нужен для внешних пользователей. Теги партнёрства требуют статуса Branded Content на аккаунте (только `fb_login_page`/`unified`) | `threads_post`, `threads_post_chain`, `threads_reply`, `threads_repost`, `ig_publish` (включая Trial Reels, `collaborators`, `user_tags`, `is_ai_generated`, `is_paid_partnership`), `ig_list_collab_invites`, `ig_respond_collab_invite` |
| **Удаление публикаций** | `threads_delete` | `instagram_manage_contents` (или `instagram_content_publish`) | `instagram_business_manage_contents` | Деструктивные инструменты (`threads.delete`, `ig.delete`); требуется подтверждение человеком (`tool_code` и `scheduled` запрещены) | `threads_delete_post`, `ig_delete_media` |
| **Комментарии, ответы и упоминания** | `threads_read_replies`, `threads_manage_replies`, `threads_manage_mentions` | `instagram_manage_comments` | `instagram_business_manage_comments` | Standard работает для ролей приложения; Advanced нужен для внешних аккаунтов | `threads_list_replies`, `threads_hide_reply`, `threads_unhide_reply`, `threads_list_pending_replies`, `threads_review_pending_reply`, `threads_list_mentions`, `ig_list_comments`, `ig_reply_comment`, `ig_hide_comment`, `ig_delete_comment`, `ig_toggle_comments`, `ig_list_mentions` |
| **Аналитика и статистика** | `threads_manage_insights` | `instagram_manage_insights` | `instagram_business_manage_insights` | Standard работает для ролей приложения; Advanced нужен для внешних аккаунтов (`views` заменяет устаревшие `impressions`/`plays`) | `threads_get_insights`, `ig_get_insights` |
| **Business Discovery и хэштеги** | — | `instagram_basic`, `pages_read_engagement`, **Instagram Public Content Access** | *Не поддерживается (`unsupported_profile`)* | Business Discovery работает со Standard Access для публичных Professional-аккаунтов; поиск по хэштегам (`ig_search_hashtag`, `ig_get_hashtag_media`, 30 уникальных тегов / 7 дней) в Live Mode требует **Instagram Public Content Access** Advanced Access | `ig_business_discovery`, `ig_search_hashtag`, `ig_get_hashtag_media` |
| **Поиск страниц Business Manager** | — | `business_management` | — | Опциональный scope, позволяющий `fb_login_page` получать собственные и клиентские страницы через `/me/businesses` | `accounts_connect` |
| **Публичный поиск и локации Threads** | `threads_profile_discovery`, `threads_keyword_search`, `threads_location_tagging` | — | — | Standard Access для `threads_profile_discovery` ограничен тестовыми хэндлами; **Advanced Access** открывает публичные профили (`>=100` подписчиков). Неодобренный `threads_keyword_search` сужает выдачу до собственных постов | `threads_lookup_profile`, `threads_search`, `threads_search_locations` |
| **Instagram DM и Private Reply** | — | `instagram_manage_messages` | `instagram_business_manage_messages` | **Требуется App Review** для внешних аккаунтов; также в мобильном приложении должен быть включён переключатель **Allow access to messages**. Соблюдает 24-часовое окно DM и 7-дневное окно `ig_private_reply` | `ig_dm_list_threads`, `ig_dm_get_thread`, `ig_dm_send`, `ig_private_reply` |
| **7-дневный тег Human Agent** | — | `human_agent` (с `instagram_manage_messages`) | `human_agent` (с `instagram_business_manage_messages`) | **Требуется App Review**. Может использоваться только живыми операторами поддержки (`--ig-dm-human-agent`) | `ig_dm_send` (`human_agent: true`) |

## 4. Агентская архитектура: одна проверка для всех клиентов

Агентствам и сервисам с несколькими брендами **не нужно** создавать и подтверждать отдельное Meta App для каждого клиента:

1. **Создайте и подтвердите одно Meta App** в верифицированном Business Portfolio вашего агентства.
2. **Пройдите Business Verification и Meta App Review один раз** для нужных разрешений (например `instagram_basic`, `instagram_content_publish`, `instagram_manage_comments`, `instagram_manage_insights`, `pages_show_list`, `business_management`, `instagram_manage_messages`, `threads_basic`, `threads_content_publish`).
3. **Разверните `--mode=remote`** (см. [Режимы работы](modes.ru.md)) или управляйте клиентскими страницами Business Portfolio через `unified` / `fb_login_page`.
4. **Подключайте клиентов через OAuth (`accounts_connect`)** без передачи паролей и без вставки сырых токенов в чат. Клиент в любой момент может отозвать доступ через `accounts_disconnect` или настройки Business Integrations в Meta.

## 5. Чек-лист Business Verification и запуска в Live Mode

Выполните все пункты до отправки заявки на App Review и переключения приложения в **Live**:

1. **Подтверждённый Meta Business Portfolio**: завершите **Business Verification** в Meta Business Suite (документы юрлица, подтверждённый домен, действующий сайт компании).
2. **URL политики конфиденциальности**: опубликуйте действующую `https://`-страницу (см. [Шаблон политики конфиденциальности](legal/privacy-policy-template.md)) в **App settings -> Basic -> Privacy Policy URL**.
3. **URL инструкций по удалению данных**: опубликуйте `https://`-страницу с описанием `accounts_disconnect` и отзыва прав в Meta (см. [Шаблон удаления данных](legal/data-deletion-template.md)) в **App settings -> Basic -> User data deletion**.
4. **Иконка, категория и контакты**: загрузите иконку 1024x1024, выберите подходящую категорию (например, Business / Social Management) и укажите отслеживаемый контактный email.
5. **HTTPS Redirect Callback URI**: добавьте `https://<public-url>/oauth/meta/callback` в настройках Threads API и Instagram / Facebook Login.
6. **Включённый App Secret Proof**: передавайте `--meta-app-secret=EXAMPLE_META_APP_SECRET` (вместе с `--meta-app-id=EXAMPLE_META_APP_ID`), чтобы каждый запрос к Graph API подписывался `appsecret_proof`.
7. **Переключатель сообщений в приложении Instagram**: на каждом тестовом Professional-аккаунте откройте Instagram -> **Настройки и конфиденциальность -> Сообщения и ответы на истории -> Управление сообщениями** и включите **Разрешить доступ к сообщениям** (**Allow access to messages**). См. [Руководство по Instagram Direct Messages](guides/instagram-dms.ru.md).
8. **Готовые тестовые данные для ревьюера**: убедитесь, что тестовые аккаунты добавлены в роли Testers и уже содержат публикации, комментарии и входящие DM, чтобы ревьюер мог проверить каждый сценарий.

## 6. Сценарий скринкаста из 7 шагов

Ревьюеры Meta отклоняют видео, где пропущен вход через OAuth, не видно подтверждение пользователя или показан неясный JSON. Запишите один непрерывный ролик 1080p длительностью 2–4 минуты без монтажных склеек на этапах авторизации:

1. **OAuth-вход и подключение аккаунта**: покажите запуск `accounts_connect` (или переход на `https://<public-url>/authorize`), выдачу запрошенных разрешений на официальном экране согласия Meta и возврат на callback-страницу.
2. **Диагностика сервера и профиль**: выполните `server_diagnostics` и `accounts_list` (или `threads_me` / `ig_me`), показав подключённый аккаунт, профиль авторизации и выданные scopes (без вывода токенов и секретов).
3. **Сценарий чтения и поиска**: продемонстрируйте чтение постов и комментариев (`threads_list_posts`, `ig_list_media`, `ig_list_comments`) и — при запросе discovery-разрешений — `threads_lookup_profile` или `ig_business_discovery` / `ig_search_hashtag`.
4. **Обязательное окно подтверждения человеком**: инициируйте запись (например `ig_publish` или `threads_post` сначала с `dry_run: true`, затем в боевом режиме) и чётко покажите экран подтверждения человеком (`mrtr`, `elicitation` или `https://<public-url>/approve/<token>` в браузере) с точным предпросмотром публикации до отправки в Meta.
5. **Публикация и проверка результата**: подтвердите операцию, дождитесь завершения и откройте опубликованный пост Threads или Reel/фото Instagram по постоянной ссылке в интерфейсе Meta.
6. **Direct Messages и `ig_private_reply` (если запрашиваются права на сообщения)**: покажите входящее сообщение через `ig_dm_list_threads` / `ig_dm_get_thread`, отправьте подтверждённый человеком ответ через `ig_dm_send` (и/или `ig_private_reply` на комментарий не старше 7 дней) и покажите доставленное сообщение во входящих Instagram.
7. **Отключение аккаунта и удаление данных**: вызовите `accounts_disconnect` (с подтверждением деструктивного действия) и покажите, что аккаунт удалён из `accounts_list`, подтверждая полный отзыв данных пользователем.

## 7. Готовый шаблон инструкции для ревьюера Meta

Скопируйте и заполните шаблон ниже в полях **«Provide verification details»** / **«Tell us how your app uses this permission»** при подаче заявки на Meta App Review:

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

## 8. Проверка перед отправкой

Перед отправкой заявки проверьте флаги запуска сервера и выполните `doctor`:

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

При появлении предупреждений о недостающих scopes или конфигурации обратитесь к [Каналы подтверждения](confirm-channels.ru.md) и [Справочник doctor](doctor.ru.md).
