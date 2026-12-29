# Подготовка медиа и брендированный PDF медиа-кит

*Read in English: [media-prep-pdf.md](media-prep-pdf.md)*

В `threads-instagram-mcp` (`v1.6.0`) добавлены опциональная подготовка видео через внешний `ffmpeg`/`ffprobe` (набор `media.prep`, включая аппаратное ускорение H.264 и контакт-листы), конвертация `PNG/WebP -> JPEG` на чистом Go в `media_stage` и генератор брендированных PDF медиа-китов в `analytics_media_kit` (`fpdf` на чистом Go с настройками по умолчанию в `<config_dir>/media-kit.yaml` и своим TTF-шрифтом, а также опциональный рендерер Typst).

## Поиск опциональных `ffmpeg` и `ffprobe`

Нормализация видео (`media_prepare_video`) и извлечение обложки (`media_extract_cover`) являются опциональными и не требуются для базового запуска сервера:

- **Запуск по умолчанию (`27` инструментов)**: набор `media.prep` не загружается автоматически и включается через `--tools=creator`, `--tools=all` или `--toolsets=...,media.prep`.
- **Ленивое обнаружение**: при первом вызове `media.prep` сервер проверяет `--ffmpeg-path` (или `ffmpeg` в `PATH`) и `--ffprobe-path` (или `ffprobe` в `PATH`) один раз за процесс, сверяя разрешённые H.264-кодеки (`libx264`, `h264_videotoolbox`, `h264_nvenc`) и поддержку AAC.
- **Явное отключение / fallback на чистый Go**: передайте `--ffmpeg-path=disabled`, чтобы отключить внешние бинарные файлы, сохранив работу `convert_to_jpeg` и PDF-генератора на чистом Go.
- **Ограничение в `--mode=remote`**: в удалённом режиме локальные пути и запуск `ffmpeg` жёстко отключены (`remote_mode_disabled`).
- **Диагностика**: команда `doctor --check=media` проверяет окружение и выдаёт `media_ffmpeg_ok` или `media_ffmpeg_missing` (подробнее в [Справочнике doctor](doctor.ru.md#media_ffmpeg_ok)).

```sh
threads-instagram-mcp doctor --check=media --ffmpeg-path=/usr/local/bin/ffmpeg --ffprobe-path=/usr/local/bin/ffprobe
threads-instagram-mcp serve --mode=local --tools=creator --media-kit-dir="$HOME/.threads-instagram-mcp/exports"
```

## `media_prepare_video` (нормализация, 9:16 и прогресс)

`media_prepare_video` (класс `ClassLocal`, без записи в Meta API) анализирует локальный видеофайл и собирает MP4 по требованиям Meta (`H.264 High@4.1 yuv420p`, CFR, закрытый GOP, AAC 48 кГц, `faststart`):

- **Профили (`target`)**: `ig_reel` (по умолчанию), `ig_story`, `ig_carousel` или `threads_video`.
- **Режимы кадра (`aspect_mode`)**: `crop` (центрированная обрезка 9:16), `pad_blur` (9:16 с размытым фоном), `pad_black` или `preserve`.
- **Аппаратное ускорение H.264 с автоматическим fallback (`--ffmpeg-hwaccel=none|auto`)**: По умолчанию используется детерминированное программное кодирование `libx264` (`none`). Флаг `--ffmpeg-hwaccel=auto` (или `allow_hwaccel: true`) выбирает `h264_videotoolbox` на Apple Silicon / macOS или `h264_nvenc` на Linux/Windows при их наличии в `ffmpeg`, а при любом ненулевом коде завершения аппаратного кодека автоматически повторяет кодирование на `libx264` (записывая `encoder_used: "libx264"` и уведомление в `warnings[]`).
- **Быстрый ремукс (`fast_remux: true`)**: перепаковывает уже совместимые H.264/AAC-файлы без перекодирования.
- **Уведомления о прогрессе MCP**: отправляет `notifications/progress` из потока `ffmpeg -progress pipe:1` с троттлингом (`~500 мс` / дельта `>= 2%`).
- **Защита от DoS и бомб**: до старта перекодирования отклоняет через `ffprobe` файлы длиннее `30` минут или крупнее `16 МП` (`4096x4096`), работает во временной директории `0700` и проверяет `max_output_bytes`.
- **Изолированный экспорт и стейджинг**: передайте относительный `.mp4` путь в `output_path` внутри `--media-kit-dir` (через `os.OpenRoot`) и `auto_stage: true`, чтобы сразу получить `staged_media_id` и `staged_url`.

```sh
threads-instagram-mcp call media_prepare_video \
  --toolsets=media.prep,media \
  --ffmpeg-hwaccel=auto \
  --args='{"path":"./clip.mov","target":"ig_reel","aspect_mode":"pad_blur","fast_remux":true,"auto_stage":true}' \
  --dry-run --json
```

## `media_extract_cover` (обложки JPEG и контакт-листы)

`media_extract_cover` (класс `ClassLocal`, идемпотентный) извлекает базовый RGB JPEG-кадр (`<= 8 МиБ`) или многокадровый контакт-лист JPEG из локального видеофайла:

- **Стратегии (`strategy`)**: `offset` (по умолчанию, использует `timestamp_ms`), `start`, `middle` или `thumbnail`.
- **Размер и сжатие**: `max_width` (`160..2048`, по умолчанию `1080`); при необходимости автоматически снижает качество JPEG до лимита `8 МиБ` и валидирует результат через `CheckIGImage`.
- **Многокадровые контакт-листы (`contact_sheet_count=4..6`)**: выбирает `4..6` равномерных кадров и склеивает их в JPEG-сетку `2x2` (4 кадра) или `3x2` (5–6 кадров) размером `<= 8 МиБ` с битовыми отметками времени `5x7` на чистом Go и метаданными `tiles[]`. **Взаимоисключающе с `auto_stage: true`** (при одновременной передаче отклоняется) и жёстко заблокировано в `--mode=remote`.
- **Экспорт и стейджинг**: поддерживает относительный `.jpg` `output_path` в `--media-kit-dir` и `auto_stage: true` (только в режиме одного кадра).
- **Вариант без `ffmpeg`**: используйте параметр `thumb_offset` (в миллисекундах) в `ig_publish`, чтобы Meta выбрала кадр обложки напрямую.

```sh
threads-instagram-mcp call media_extract_cover \
  --toolsets=media.prep,media \
  --args='{"path":"./reel.mp4","strategy":"middle","max_width":1080,"auto_stage":true}' \
  --json

threads-instagram-mcp call media_extract_cover \
  --toolsets=media.prep,media \
  --args='{"path":"./reel.mp4","contact_sheet_count":4,"output_path":"covers/reel-sheet.jpg"}' \
  --media-kit-dir="$HOME/.threads-instagram-mcp/exports" \
  --json
```

## Конвертация `PNG/WebP -> JPEG` на чистом Go (`convert_to_jpeg`)

Публикация одиночных изображений и каруселей в Instagram требует базовый JPEG. В `media_stage` можно передать `convert_to_jpeg: true` для преобразования локальных или base64-изображений `PNG` и `WebP` на чистом Go (без `ffmpeg` и CGO):

- **Композитинг альфа-канала**: прозрачный фон накладывается на сплошной белый (`#FFFFFF`).
- **Защита от распаковочных бомб**: заголовки проверяются через `DecodeConfig` до выделения памяти под пиксели (`<= 2048x2048`, `<= 16 МП`, итог `<= 8 МиБ`).
- **Прозрачность метаданных**: при конвертации `media_stage` возвращает `converted_from` (`image/png` или `image/webp`) и `content_type: "image/jpeg"`.

```json
{
  "path": "./graphic.png",
  "convert_to_jpeg": true
}
```

## Брендированный PDF медиа-кит (`analytics_media_kit`)

Инструмент `analytics_media_kit` (набор `insights`, `ClassRead`) формирует спонсорские PDF медиа-киты на чистом Go (`github.com/go-pdf/fpdf`, без CGO по умолчанию) или через опциональный внешний рендерер Typst при `format` равном `"pdf"` или `"both"`:

- **Шрифты для латиницы и кириллицы и свой `.ttf`**: в бинарник встроены gzip-сжатые TrueType-шрифты `IstokWeb` Regular и Bold с полной поддержкой латиницы и кириллицы. В режимах `local` и `daemon` можно передать локальный `.ttf`-файл через `brand.font_override_path` (проверяется как обычный файл `<= 12 МиБ` с заголовком TrueType; жёстко заблокирован в `--mode=remote`).
- **Настройки бренда по умолчанию (`<config_dir>/media-kit.yaml`)**: опциональный файл `media-kit.yaml` (`<= 256 КиБ`, строгая валидация полей) внутри `<config_dir>` сервера задаёт постоянные значения `accent_hex`, `tagline`, `contact_email`, `website_url`, `logo_path`, `page_size`, `font_override_path` и `rate_card` для `analytics_media_kit` и выгрузки PDF из Web Studio. Параметры `brand` в вызове переопределяют значения из файла.
- **Брендинг (`brand`)**: `accent_hex` (`#RRGGBB` с автоподбором контраста текста по WCAG AA), `tagline`, `contact_email`, `website_url` (`https://`), `logo_path`, `page_size` (`A4` по умолчанию или `Letter`) и `rate_card` (до `10` позиций).
- **Опциональный внешний рендерер Typst (`--pdf-renderer=typst`)**: по умолчанию используется `--pdf-renderer=fpdf` без внешних зависимостей. С флагом `--pdf-renderer=typst` (и опциональным абсолютным `--typst-path=PATH`) встроенный шаблон компилируется через `typst compile --root <jobDir> template.typ out.pdf` внутри изолированной директории `0700` (таймаут `30s`, лимит PDF `32 МиБ`). Весь недоверенный текст Meta передаётся строго в `data.json` и читается через `json("data.json")` без подстановки в код `.typ` (защита от инъекции шаблона). Жёстко заблокирован в `--mode=remote`.
- **Векторные графики и превью**: строит векторные диаграммы демографии, разбивку по форматам за 30/90 дней и опциональные превью лучших публикаций (`include_thumbnails: true`).
- **Доставка через ресурс MCP**: готовый PDF сохраняется в ограниченном LRU-кэше с привязкой к принципалу и возвращается в `pdf_resource_uri` (`threads-instagram-mcp://media-kit/{id}.pdf`, `application/pdf`) вместе с `pdf_bytes`, `pdf_pages` и `pdf_sha256`.
- **Изолированный локальный экспорт**: в режимах `local` и `daemon` относительный `.pdf` путь `output_path` атомарно записывается в `--media-kit-dir` через `os.OpenRoot`.
- **Безопасность в `--mode=remote`**: локальные `output_path`, `brand.logo_path`, `brand.font_override_path` (включая значения из `media-kit.yaml`) и `--pdf-renderer=typst` жёстко блокируются до любого обращения к ФС или Meta API. Удалённые клиенты читают PDF на чистом Go через `threads-instagram-mcp://media-kit/{id}.pdf` или `include_pdf_base64: true` (лимит `2 МиБ`).

```yaml
# Optional <config_dir>/media-kit.yaml persisted brand defaults
accent_hex: "#0F172A"
tagline: "EXAMPLE_TAGLINE"
contact_email: "creator@example.com"
website_url: "https://example.com"
page_size: "A4"
font_override_path: "./fonts/ExampleSans-Regular.ttf"
```

```sh
threads-instagram-mcp call analytics_media_kit \
  --toolsets=insights \
  --pdf-renderer=typst \
  --typst-path=/usr/local/bin/typst \
  --args='{"creator_name":"EXAMPLE_CREATOR","format":"both","output_path":"kits/q4-kit.pdf","brand":{"accent_hex":"#0F172A","page_size":"A4"}}' \
  --media-kit-dir="$HOME/.threads-instagram-mcp/exports" \
  --json
```
