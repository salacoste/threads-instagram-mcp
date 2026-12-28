# Настройка Meta App

*Read in English: [meta-app-setup.md](meta-app-setup.md)*

Это пошаговое руководство поможет с нуля создать приложение Meta для Threads, добавить себя как Threads Tester, выбрать нужные права (scopes), настроить HTTPS Redirect URI и при необходимости выполнить ручной импорт долгоживущего токена.

<a id="create-app"></a>
## 1. Создание Meta App и подключение Threads

1. Откройте панель [Meta for Developers](https://developers.facebook.com/apps/) и нажмите **Create App**.
2. Укажите название приложения (например `EXAMPLE_MY_THREADS_APP`) и контактный email.
3. В разделе **Use cases** выберите **Access the Threads API** (или добавьте продукт **Threads API** на панели приложения).
4. Откройте **App settings -> Basic** и скопируйте **App ID** (`EXAMPLE_META_APP_ID`) и **App secret** (`EXAMPLE_META_APP_SECRET`). Никогда не сохраняйте реальные секреты в репозитории или промптах.

<a id="threads-tester"></a>
## 2. Добавление себя в Threads Tester

Пока приложение находится в режиме Development, авторизовываться и публиковать через него могут только приглашённые тестировщики Threads Tester:

1. В панели Meta App откройте **App roles -> Roles** (или **Threads API -> Tester management**).
2. Нажмите **Add People**, выберите **Threads Tester** и укажите ваш хэндл Threads (`@EXAMPLE_HANDLE`).
3. Откройте приложение Threads или [threads.net](https://www.threads.net/), перейдите в **Settings -> Account -> Website permissions -> Invites** и нажмите **Accept** для приглашения от вашего приложения.

> [!IMPORTANT]
> **Срок гранта 90 дней и правило 2027-03-22**
> - Грант доступа к данным Meta Threads истекает каждые **90 дней** (отдельно от 60-дневного долгоживущего токена). `doctor` и `accounts_list` выводят `grant_expiring` за 14 дней до истечения и `grant_expired` после истечения; для продления переподключите аккаунт через OAuth.
> - С **2027-03-22** (`2027-03-22T00:00:00Z`) Meta требует, чтобы подключённые аккаунты Threads были **публичными профилями пользователей 18+** (`rule_2027_public_18plus`).

<a id="scopes"></a>
## 3. Выбор требуемых разрешений (Scopes)

В разделе **Use cases -> Access the Threads API -> Customize / Permissions** включите разрешения для нужных наборов инструментов (toolsets). Право `threads_basic` требуется всегда; полный список для всех наборов Threads:

| Scope | Набор инструментов | Назначение |
|---|---|---|
| `threads_basic` | Все наборы (всегда обязательно) | Чтение профиля (`threads_me`) и базовых метаданных постов |
| `threads_content_publish` | `threads.write` | Публикация постов, цепочек, ответов и репостов (`threads_post`, `threads_post_chain`, `threads_reply`, `threads_repost`) |
| `threads_read_replies` | `threads.read` | Чтение ответов и веток обсуждения (`threads_list_replies`, `inbox_list`) |
| `threads_keyword_search` | `threads.read` | Поиск постов Threads по ключевым словам (`threads_search`) |
| `threads_manage_mentions` | `threads.read` | Просмотр упоминаний (`threads_list_mentions`) |
| `threads_manage_replies` | `threads.moderation` | Скрытие, показ и модерация ожидающих ответов (`threads_hide_reply`, `threads_unhide_reply`, `threads_list_pending_replies`, `threads_review_pending_reply`) |
| `threads_manage_insights` | `insights` | Чтение статистики постов и аккаунта (`threads_get_insights`) |
| `threads_delete` | `threads.delete` | Удаление постов (`threads_delete_post`) |

При использовании стандартного набора (`accounts,media,ops,threads.read,threads.write`) включите как минимум `threads_basic`, `threads_content_publish`, `threads_read_replies`, `threads_keyword_search` и `threads_manage_mentions`.

<a id="https-redirect"></a>
## 4. Настройка HTTPS Redirect URI

Meta Threads OAuth требует `https://` Redirect URI (обычный `http://` не допускается):

1. Откройте **Use cases -> Access the Threads API -> Settings -> Redirect Callback URLs**.
2. В режиме `remote` (`--mode=remote --public-url=https://mcp.example.com`) добавьте:

```text
https://mcp.example.com/oauth/meta/callback
```

3. Запустите сервер с учётными данными вашего Meta App:

```sh
threads-instagram-mcp serve \
  --mode=remote \
  --public-url=https://mcp.example.com \
  --kek-file="$HOME/.threads-instagram-mcp/kek.key" \
  --meta-app-id=EXAMPLE_META_APP_ID \
  --meta-app-secret=EXAMPLE_META_APP_SECRET
```

<a id="tunnel-for-local"></a>
## 5. Туннель для локального тестирования OAuth

Если вы хотите проверить OAuth-авторизацию с локальной машины без публичного домена, поднимите временный HTTPS-туннель к локальному порту (`8080`) и зарегистрируйте его URL вида `https://.../oauth/meta/callback` в панели Meta App:

```sh
ngrok http 8080
```

Затем передайте базовый HTTPS-адрес туннеля в `--public-url=https://EXAMPLE_TUNNEL.ngrok-free.app` при запуске `serve --mode=remote`. Для работы в режиме `local` stdio без публичного HTTPS-эндпоинта используйте ручной импорт токена из следующего шага.

<a id="token-import"></a>
## 6. Резервный вариант: ручной импорт токена (`accounts import`)

В режимах `local` и `daemon` (или если OAuth-колбэки недоступны) сгенерируйте долгоживущий пользовательский токен Threads в интерфейсе Meta и импортируйте его через `stdin` или переменную окружения. Никогда не передавайте сырой токен аргументом командной строки (флаг `--token` принудительно запрещён во избежание утечки в списке процессов и истории оболочки).

```sh
head -c 32 /dev/urandom | base64 > ~/.threads-instagram-mcp/kek.key
chmod 600 ~/.threads-instagram-mcp/kek.key
printf '%s\n' 'EXAMPLE_THREADS_TOKEN' | threads-instagram-mcp accounts import \
  --platform=threads \
  --kek-file="$HOME/.threads-instagram-mcp/kek.key" \
  --token-stdin \
  --label=EXAMPLE_HANDLE
```

Либо прочитайте токен из отдельной переменной окружения:

```sh
export EXAMPLE_TOKEN_VAR='EXAMPLE_THREADS_TOKEN'
threads-instagram-mcp accounts import \
  --platform=threads \
  --kek-file="$HOME/.threads-instagram-mcp/kek.key" \
  --token-env=EXAMPLE_TOKEN_VAR \
  --label=EXAMPLE_HANDLE
```

Проверьте импортированный аккаунт (секретные байты токена в вывод не попадают):

```sh
threads-instagram-mcp accounts list
```
