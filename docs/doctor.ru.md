# Справочник кодов диагностики Doctor

*Read in English: [doctor.md](doctor.md)*

Запустите `threads-instagram-mcp doctor`, чтобы проверить конфигурацию, ключ шифрования (KEK), базу SQLite WAL, подключённые аккаунты, 90-дневные гранты, правило 2027-03-22, публикацию и проверку медиа, квоты/предохранители, цепочку аудита, безопасность `remote`-режима, готовность к App Review и функции аналитики (`--check=intel`).

```sh
threads-instagram-mcp doctor --check=all --json
```

Коды возврата: `0` — все проверки пройдены (допускаются предупреждения), `1` — одна или несколько проверок завершились ошибкой, `2` — некорректные флаги командной строки.

## account_ineligible

- **Check:** `accounts` | **Status:** `fail`
- **Значение:** подключённый аккаунт Threads не соответствует требованию Meta о публичном профиле 18+.
- **Fix:** Убедитесь, что `@<handle>` является публичным профилем пользователя 18+, и переподключите его через `accounts_connect` или `accounts import`.

## account_reauth_required

- **Check:** `accounts` | **Status:** `fail`
- **Значение:** аккаунт помечен как `reauth_required` после отклонения учётных данных или отзыва доступа со стороны Meta.
- **Fix:** Переподключите `@<handle>` через OAuth (`accounts_connect`) или импортируйте свежий долгоживущий токен командой `accounts import`.

## accounts_none

- **Check:** `accounts` | **Status:** `warn`
- **Значение:** в SQLite не найдено ни одного активного подключённого аккаунта для данного принципала.
- **Fix:** Выполните `threads-instagram-mcp accounts import --platform=threads --token-stdin` или подключите аккаунт через OAuth (`accounts_connect`).

## accounts_ok

- **Check:** `accounts` | **Status:** `ok`
- **Значение:** найден хотя бы один активный аккаунт со всеми требуемыми правами для включённых наборов инструментов.
- **Fix:** Действий не требуется.

## app_review_discovery_pending

- **Check:** `app_review` | **Status:** `warn`
- **Значение:** у подключённого аккаунта отсутствует одобрение Meta App Review или совместимый профиль авторизации Instagram для функций поиска (`threads_profile_discovery`, либо `fb_login_page`/`unified` с `instagram_basic` для `business_discovery` и поиска по хэштегам).
- **Fix:** Пройдите Meta App Review для `threads_profile_discovery` (см. [Meta App Review](meta-app-review.ru.md)) или подключите Instagram через профиль `fb_login_page`/`unified` и переподключите `@<handle>`.

## app_review_dm_pending

- **Check:** `app_review` | **Status:** `warn`
- **Значение:** у подключённого аккаунта Instagram отсутствует разрешение `instagram_manage_messages` (или `HUMAN_AGENT`, если включён `ig_dm.human_agent_enabled`), требующее одобрения в Meta App Review.
- **Fix:** Пройдите Meta App Review для `instagram_manage_messages` (и `HUMAN_AGENT`, если он включён; см. [Meta App Review](meta-app-review.ru.md)) и переподключите `@<handle>`.

## app_review_ok

- **Check:** `app_review` | **Status:** `ok`
- **Значение:** все подключённые аккаунты удовлетворяют требованиям Meta App Review для стандартной публикации, поиска Instagram, личных сообщений Instagram (DM) и поиска профилей Threads.
- **Fix:** Действий не требуется.

## app_review_scope_missing

- **Check:** `app_review` | **Status:** `warn`
- **Значение:** не найдены подключённые аккаунты или у одного из аккаунтов отсутствуют базовые разрешения для публикации (`threads_basic`/`threads_content_publish` или `instagram_basic`/`instagram_content_publish`).
- **Fix:** Запросите недостающие базовые разрешения публикации в панели Meta App (см. [Meta App Review](meta-app-review.ru.md)) и переподключите `@<handle>`.

## audit_chain_broken

- **Check:** `audit_chain` | **Status:** `fail`
- **Значение:** цепочка SHA-256 хэшей в таблице `audit_log` нарушена на записи `first_bad_seq`.
- **Fix:** Проверьте несанкционированные изменения в `audit_log`, начиная с `first_bad_seq`, с помощью `threads-instagram-mcp audit verify` и восстановите базу из проверенной резервной копии.

## audit_chain_error

- **Check:** `audit_chain` | **Status:** `fail`
- **Значение:** `doctor` не смог прочитать или проверить `audit_log` из-за ошибки базы данных или прав доступа.
- **Fix:** Проверьте целостность файла SQLite, права доступа и значение `--db-path`.

## audit_chain_ok

- **Check:** `audit_chain` | **Status:** `ok`
- **Значение:** цепочка хэшей `audit_log` полностью целостна.
- **Fix:** Действий не требуется.

## breaker_open

- **Check:** `quota_breakers` | **Status:** `fail`
- **Значение:** предохранитель записи (circuit breaker) для аккаунта разомкнут после серии ошибок API или превышения лимитов.
- **Fix:** Дождитесь `<resets_at>` или, после устранения причины, выполните `threads-instagram-mcp breaker reset --account=<handle>`.

## check_skipped

- **Check:** `all` | **Status:** `skip`
- **Значение:** проверка пропущена, так как завершилась ошибкой одна из базовых проверок (`config`, `kek` или `store`).
- **Fix:** Устраните ошибку предыдущей базовой проверки и повторно запустите `threads-instagram-mcp doctor`.

## config_invalid

- **Check:** `config` | **Status:** `fail`
- **Значение:** ошибка загрузки или валидации конфигурации (неизвестный ключ, неверный `--mode` / `--log-level` или отсутствует `--public-url` в режиме `remote`).
- **Fix:** Исправьте некорректные ключи или флаги и проверьте итог командой `threads-instagram-mcp config show`.

## config_ok

- **Check:** `config` | **Status:** `ok`
- **Значение:** итоговая конфигурация загружена и прошла проверку.
- **Fix:** Действий не требуется.

## grant_expired

- **Check:** `tokens_grant` | **Status:** `fail`
- **Значение:** 90-дневный грант доступа к данным Meta Threads для аккаунта истёк.
- **Fix:** Переподключите `@<handle>` через Meta OAuth для продления 90-дневного гранта.

## grant_expiring

- **Check:** `tokens_grant` | **Status:** `warn`
- **Значение:** 90-дневный грант доступа к данным Meta Threads истекает менее чем через 14 дней.
- **Fix:** Переподключите `@<handle>` через Meta OAuth до истечения срока, чтобы обновить 90-дневный грант.

## intel_ad_library_missing

- **Check:** `intel` | **Status:** `warn`
- **Значение:** не найден ни запечатанный токен `vault:meta.ad_library_token`, ни подключённый аккаунт Instagram с профилем `fb_login_page`/`unified` для работы `meta_ad_library_search`.
- **Fix:** Выполните `threads-instagram-mcp intel ad-library set-token --token-stdin` или подключите аккаунт Instagram через профиль `fb_login_page` или `unified`.

## intel_ad_library_ok

- **Check:** `intel` | **Status:** `ok`
- **Значение:** учётные данные Meta Ad Library доступны из шифрованного хранилища или совместимого подключённого аккаунта Instagram.
- **Fix:** Действий не требуется.

## intel_ig_profile_ok

- **Check:** `intel` | **Status:** `ok`
- **Значение:** хотя бы один подключённый аккаунт Instagram использует профиль `fb_login_page` или `unified`, что открывает Business Discovery, поиск по хештегам и радары трендов.
- **Fix:** Действий не требуется.

## intel_ig_profile_unsupported

- **Check:** `intel` | **Status:** `warn`
- **Значение:** не подключён ни один аккаунт Instagram с профилем `fb_login_page` или `unified` (или используются аккаунты `ig_login`), поэтому Business Discovery и радары по хештегам недоступны.
- **Fix:** Подключите аккаунт Instagram через профиль авторизации `fb_login_page` или `unified`, чтобы включить Business Discovery, поиск по хештегам и радары трендов.

## intel_oembed_missing

- **Check:** `intel` | **Status:** `warn`
- **Значение:** отсутствует подключённый аккаунт Instagram или Threads с токеном для аутентификации запросов `intel_oembed_lookup`.
- **Fix:** Подключите аккаунт Instagram или Threads с правом Meta oEmbed Read, чтобы включить обогащение через `intel_oembed_lookup`.

## intel_oembed_ok

- **Check:** `intel` | **Status:** `ok`
- **Значение:** доступен токен подключённого аккаунта Instagram или Threads для запросов Meta oEmbed Read.
- **Fix:** Действий не требуется.

## kek_mismatch

- **Check:** `kek` | **Status:** `fail`
- **Значение:** текущий KEK не может расшифровать существующие записи в таблицах `tokens`, `meta_apps` или `vault_items`.
- **Fix:** Верните исходный KEK, которым шифровалась база, или выполните перешифрование на новый ключ через `threads-instagram-mcp keys rotate`.

## kek_ok

- **Check:** `kek` | **Status:** `ok`
- **Значение:** валидный 256-битный KEK получен и проверен на существующих зашифрованных записях.
- **Fix:** Действий не требуется.

## kek_permissions

- **Check:** `kek` | **Status:** `fail`
- **Значение:** слишком открытые права на файл KEK (требуются ровно `0600` и владелец — текущий пользователь).
- **Fix:** Выполните `chmod 600` для файла KEK (`--kek-file`).

## kek_unavailable

- **Check:** `kek` | **Status:** `fail`
- **Значение:** валидный 256-битный KEK не найден ни в системном keyring, ни в `THREADS_INSTAGRAM_MCP_KEK`, ни в `--kek-file`.
- **Fix:** Настройте KEK в системном keyring (`threads-instagram-mcp/kek`), в `THREADS_INSTAGRAM_MCP_KEK` или в файле с правами `0600` через `--kek-file`.

## media_ffmpeg_missing

- **Check:** `media` | **Status:** `warn`
- **Значение:** опциональные внешние утилиты `ffmpeg`/`ffprobe` (или требуемые кодеки H.264/AAC) не найдены либо отключены; встроенная pure-Go валидация и экспорт PDF Media Kit продолжают работать в полном объёме.
- **Fix:** Установите `ffmpeg` и `ffprobe` (либо укажите `--ffmpeg-path` / `media.ffmpeg_path`), чтобы включить опциональные инструменты `media_prepare_video` и `media_extract_cover`.

## media_ffmpeg_ok

- **Check:** `media` | **Status:** `ok`
- **Значение:** опциональные внешние утилиты `ffmpeg` и `ffprobe` с требуемыми кодеками H.264 и AAC доступны для локальной подготовки медиа.
- **Fix:** Действий не требуется.

## media_ok

- **Check:** `media` | **Status:** `ok`
- **Значение:** размещение тестового медиафайла, проверка по HTTP (`200 OK` без редиректов) и очистка прошли успешно (либо выбран режим `none`).
- **Fix:** Действий не требуется.

## media_probe_failed

- **Check:** `media` | **Status:** `fail`
- **Значение:** внешняя HTTP `GET`/`HEAD` проверка URL медиафайла не удалась (статус не 200, редирект, ошибка TLS/DNS или неверный тип контента).
- **Fix:** Убедитесь, что URL медиафайла возвращает HTTP `200` без редиректов, и проверьте `--public-url`; для presigned S3 попробуйте `--media-url=public`.

## media_stage_failed

- **Check:** `media` | **Status:** `fail`
- **Значение:** не удалось разместить тестовый файл на настроенном хостинге медиа (`self` или `s3`).
- **Fix:** Проверьте конфигурацию хостинга медиа, ключи/бакет/эндпоинт S3, доступ к базе данных и `--public-url`.

## public_url_missing

- **Check:** `remote_security` | **Status:** `fail`
- **Значение:** режим `remote` требует `--public-url` (или `public_url` в конфиге), но значение не задано.
- **Fix:** Укажите `--public-url=https://...` при запуске в режиме `remote`.

## public_url_not_https

- **Check:** `remote_security` | **Status:** `fail`
- **Значение:** `--public-url` в режиме `remote` не использует `https://` (и флаг `--allow-insecure-public-url` не задан).
- **Fix:** Используйте `https://` URL в `--public-url` для режима `remote`.

## public_url_unreachable

- **Check:** `remote_security` | **Status:** `fail`
- **Значение:** запрос к `<public-url>/healthz` не вернул HTTP `200`.
- **Fix:** Проверьте, что `<public-url>/healthz` доступен через ваш TLS reverse proxy и возвращает HTTP `200`.

## quota_exhausted

- **Check:** `quota_breakers` | **Status:** `fail`
- **Значение:** достигнут или превышен скользящий 24-часовой лимит квоты на публикации или ответы (`used >= limit`).
- **Fix:** Дождитесь `<resets_at>` перед отправкой новых операций записи.

## quota_near_limit

- **Check:** `quota_breakers` | **Status:** `warn`
- **Значение:** использование квоты достигло 90% или более от 24-часового лимита.
- **Fix:** Снизьте частоту операций записи или дождитесь `<resets_at>`.

## quota_ok

- **Check:** `quota_breakers` | **Status:** `ok`
- **Значение:** использование квот ниже 90% и предохранители записи не разомкнуты.
- **Fix:** Действий не требуется.

## remote_kek_missing

- **Check:** `remote_security` | **Status:** `fail`
- **Значение:** режим `remote` требует рабочий провайдер KEK, но он отсутствует или недоступен.
- **Fix:** Настройте провайдер KEK (`--kek-file`, `THREADS_INSTAGRAM_MCP_KEK` или системный keyring) перед запуском в режиме `remote`.

## remote_security_ok

- **Check:** `remote_security` | **Status:** `ok`
- **Значение:** проверки HTTPS `--public-url`, доступности `/healthz` и KEK для `remote`-режима пройдены.
- **Fix:** Действий не требуется.

## remote_security_skipped

- **Check:** `remote_security` | **Status:** `skip`
- **Значение:** проверки безопасности `remote`-режима пропущены, так как выбран режим `local` или `daemon`.
- **Fix:** Действий не требуется вне режима `remote`.

## rule_2027_public_18plus

- **Check:** `tokens_grant` | **Status:** `warn`
- **Значение:** предупреждение до `2027-03-22T00:00:00Z` о том, что доступ к Threads API потребует публичного профиля 18+.
- **Fix:** Убедитесь, что `@<handle>` является публичным профилем пользователя 18+ до `2027-03-22T00:00:00Z`.

## scope_missing

- **Check:** `accounts` | **Status:** `fail`
- **Значение:** у токена аккаунта отсутствуют одно или несколько разрешений (scopes), требуемых включёнными `--toolsets`.
- **Fix:** Включите недостающие права в панели Meta App (см. [Настройка Meta App](meta-app-setup.ru.md#scopes)) и переподключите `@<handle>`.

## store_migrations_pending

- **Check:** `store` | **Status:** `fail`
- **Значение:** в базе данных SQLite есть неприменённые миграции схемы.
- **Fix:** Примените миграции, открыв базу стандартной командой CLI или сервера (например, `accounts list` или `serve`).

## store_not_wal

- **Check:** `store` | **Status:** `warn`
- **Значение:** база данных SQLite не использует режим журналирования `WAL`.
- **Fix:** Включите режим WAL (`PRAGMA journal_mode=WAL;`) для файла базы данных SQLite.

## store_ok

- **Check:** `store` | **Status:** `ok`
- **Значение:** база данных SQLite открыта, работает в режиме WAL, и все миграции применены.
- **Fix:** Действий не требуется.

## store_unavailable

- **Check:** `store` | **Status:** `fail`
- **Значение:** файл базы данных SQLite отсутствует, является каталогом или недоступен для открытия.
- **Fix:** Убедитесь, что `--db-path` указывает на доступный путь, и при первом запуске инициализируйте базу стандартной командой.

## token_expired

- **Check:** `tokens_grant` | **Status:** `fail`
- **Значение:** срок действия долгоживущего токена Threads (`expires_at`) истёк.
- **Fix:** Переподключите `@<handle>` через OAuth (`accounts_connect`) или импортируйте новый долгоживущий токен командой `accounts import`.

## token_expiring

- **Check:** `tokens_grant` | **Status:** `warn`
- **Значение:** срок действия долгоживущего токена Threads истекает менее чем через 7 дней.
- **Fix:** Обновите токен или переподключите `@<handle>` до истечения срока.

## token_invalid

- **Check:** `tokens_grant` | **Status:** `fail`
- **Значение:** у аккаунта отсутствует валидная или расшифровываемая запись токена в таблице `tokens`.
- **Fix:** Переподключите `@<handle>` через OAuth или импортируйте валидный долгоживущий токен через `accounts import`.

## tokens_grant_ok

- **Check:** `tokens_grant` | **Status:** `ok`
- **Значение:** сохранённые токены и 90-дневные гранты доступа действительны и не приближаются к истечению.
- **Fix:** Действий не требуется.
