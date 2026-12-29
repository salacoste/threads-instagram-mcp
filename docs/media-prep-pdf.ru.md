# Подготовка медиа и брендированный PDF медиа-кит

*Read in English: [media-prep-pdf.md](media-prep-pdf.md)*

В `threads-instagram-mcp` (`v1.4.0`) добавлены опциональная подготовка видео через внешний `ffmpeg`/`ffprobe` (набор `media.prep`), конвертация `PNG/WebP -> JPEG` на чистом Go в `media_stage` и генератор брендированных PDF медиа-китов на чистом Go в `analytics_media_kit`.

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
- **Быстрый ремукс (`fast_remux: true`)**: перепаковывает уже совместимые H.264/AAC-файлы без перекодирования.
- **Уведомления о прогрессе MCP**: отправляет `notifications/progress` из потока `ffmpeg -progress pipe:1` с троттлингом (`~500 мс` / дельта `>= 2%`).
- **Защита от DoS и бомб**: до старта перекодирования отклоняет через `ffprobe` файлы длиннее `30` минут или крупнее `16 МП` (`4096x4096`), работает во временной директории `0700` и проверяет `max_output_bytes`.
- **Изолированный экспорт и стейджинг**: передайте относительный `.mp4` путь в `output_path` внутри `--media-kit-dir` (через `os.OpenRoot`) и `auto_stage: true`, чтобы сразу получить `staged_media_id` и `staged_url`.

```sh
threads-instagram-mcp call media_prepare_video \
  --toolsets=media.prep,media \
  --args='{"path":"./clip.mov","target":"ig_reel","aspect_mode":"pad_blur","fast_remux":true,"auto_stage":true}' \
  --dry-run --json
```

## `media_extract_cover` (обложки JPEG)

`media_extract_cover` (класс `ClassLocal`, идемпотентный) извлекает базовый RGB JPEG-кадр (`<= 8 МиБ`) из локального видеофайла:

- **Стратегии (`strategy`)**: `offset` (по умолчанию, использует `timestamp_ms`), `start`, `middle` или `thumbnail`.
- **Размер и сжатие**: `max_width` (`160..2048`, по умолчанию `1080`); при необходимости автоматически снижает качество JPEG до лимита `8 МиБ` и валидирует результат через `CheckIGImage`.
- **Экспорт и стейджинг**: поддерживает относительный `.jpg` `output_path` в `--media-kit-dir` и `auto_stage: true`.
- **Вариант без `ffmpeg`**: используйте параметр `thumb_offset` (в миллисекундах) в `ig_publish`, чтобы Meta выбрала кадр обложки напрямую.

```sh
threads-instagram-mcp call media_extract_cover \
  --toolsets=media.prep,media \
  --args='{"path":"./reel.mp4","strategy":"middle","max_width":1080,"auto_stage":true}' \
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

Инструмент `analytics_media_kit` (набор `insights`, `ClassRead`) формирует спонсорские PDF медиа-киты на чистом Go (`github.com/go-pdf/fpdf`, без CGO) при `format` равном `"pdf"` или `"both"`:

- **Шрифты для латиницы и кириллицы**: в бинарник встроены gzip-сжатые TrueType-шрифты `IstokWeb` Regular и Bold с полной поддержкой латиницы и кириллицы (в `local`/`daemon` доступен свой `brand.font_path`).
- **Брендинг (`brand`)**: `accent_hex` (`#RRGGBB` с автоподбором контраста текста по WCAG AA), `tagline`, `contact_email`, `website_url` (`https://`), `logo_path`, `page_size` (`A4` по умолчанию или `Letter`) и `rate_card` (до `10` позиций).
- **Векторные графики и превью**: строит векторные диаграммы демографии, разбивку по форматам за 30/90 дней и опциональные превью лучших публикаций (`include_thumbnails: true`).
- **Доставка через ресурс MCP**: готовый PDF сохраняется в ограниченном LRU-кэше с привязкой к принципалу и возвращается в `pdf_resource_uri` (`threads-instagram-mcp://media-kit/{id}.pdf`, `application/pdf`) вместе с `pdf_bytes`, `pdf_pages` и `pdf_sha256`.
- **Изолированный локальный экспорт**: в режимах `local` и `daemon` относительный `.pdf` путь `output_path` атомарно записывается в `--media-kit-dir` через `os.OpenRoot`.
- **Безопасность в `--mode=remote`**: локальные `output_path`, `brand.logo_path` и `brand.font_path` отклоняются до любого обращения к ФС или Meta API. Удалённые клиенты читают ресурс `threads-instagram-mcp://media-kit/{id}.pdf` или запрашивают `include_pdf_base64: true` (лимит `2 МиБ`).

```sh
threads-instagram-mcp call analytics_media_kit \
  --toolsets=insights \
  --args='{"creator_name":"EXAMPLE_CREATOR","format":"both","output_path":"kits/q4-kit.pdf","brand":{"accent_hex":"#0F172A","page_size":"A4"}}' \
  --media-kit-dir="$HOME/.threads-instagram-mcp/exports" \
  --json
```
