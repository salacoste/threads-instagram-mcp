# Media Preparation & Branded PDF Media Kit

*Читать на русском: [media-prep-pdf.ru.md](media-prep-pdf.ru.md)*

`threads-instagram-mcp` (`v1.4.0`) adds optional external `ffmpeg`/`ffprobe` video preparation (`media.prep` toolset), pure-Go `PNG/WebP -> JPEG` image conversion on `media_stage`, and a pure-Go branded PDF generator inside `analytics_media_kit`.

## Optional `ffmpeg` & `ffprobe` Discovery

Video normalization (`media_prepare_video`) and cover extraction (`media_extract_cover`) are optional and remain cleanly separated from the core server binary:

- **Default startup (`27` tools)**: `media.prep` is opt-in and not loaded unless enabled via `--tools=creator`, `--tools=all`, or `--toolsets=...,media.prep`.
- **Lazy discovery**: When a `media.prep` call runs, the server probes `--ffmpeg-path` (or `ffmpeg` on `PATH`) and `--ffprobe-path` (or `ffprobe` on `PATH`) once per process, validating allowlisted H.264 encoders (`libx264`, `h264_videotoolbox`, `h264_nvenc`) and AAC audio support.
- **Explicit disable / pure-Go fallback**: Pass `--ffmpeg-path=disabled` to skip external binaries while keeping pure-Go `convert_to_jpeg` and PDF Media Kit rendering active.
- **Remote mode restriction**: In `--mode=remote`, local file paths and external `ffmpeg` execution are hard-disabled (`remote_mode_disabled`).
- **Diagnostics**: Check readiness with `doctor --check=media`, which reports `media_ffmpeg_ok` or `media_ffmpeg_missing` (see [Doctor Reference](doctor.md#media_ffmpeg_ok)).

```sh
threads-instagram-mcp doctor --check=media --ffmpeg-path=/usr/local/bin/ffmpeg --ffprobe-path=/usr/local/bin/ffprobe
threads-instagram-mcp serve --mode=local --tools=creator --media-kit-dir="$HOME/.threads-instagram-mcp/exports"
```

## `media_prepare_video` (Normalization, 9:16 Aspect & Progress)

`media_prepare_video` (`ClassLocal`, zero Meta API writes) probes a local video file and prepares a Meta-compliant MP4 (`H.264 High@4.1 yuv420p`, CFR, closed GOP, AAC 48 kHz, `faststart`):

- **Targets (`target`)**: `ig_reel` (default), `ig_story`, `ig_carousel`, or `threads_video`.
- **Aspect modes (`aspect_mode`)**: `crop` (center 9:16 fill), `pad_blur` (9:16 blurred background fill), `pad_black`, or `preserve`.
- **Fast remux (`fast_remux: true`)**: Remuxes already-compliant H.264/AAC inputs without re-encoding, saving CPU and time.
- **MCP progress notifications**: Emits throttled `notifications/progress` updates parsed from `ffmpeg -progress pipe:1` (`~500 ms` / `>= 2%` delta).
- **Bomb & size guards**: Rejects inputs over `30` minutes or `16 MP` (`4096x4096`) via `ffprobe` before transcoding, runs inside a `0700` scratch directory, and enforces optional `max_output_bytes`.
- **Confined export & staging**: Set `output_path` to a relative `.mp4` path under `--media-kit-dir` (confined via `os.OpenRoot`), and pass `auto_stage: true` to receive `staged_media_id` and `staged_url` immediately.

```sh
threads-instagram-mcp call media_prepare_video \
  --toolsets=media.prep,media \
  --args='{"path":"./clip.mov","target":"ig_reel","aspect_mode":"pad_blur","fast_remux":true,"auto_stage":true}' \
  --dry-run --json
```

## `media_extract_cover` (JPEG Cover Frames)

`media_extract_cover` (`ClassLocal`, idempotent) extracts a single Meta-compliant baseline RGB JPEG cover frame (`<= 8 MiB`) from a local video:

- **Strategies (`strategy`)**: `offset` (default, uses `timestamp_ms`), `start`, `middle`, or `thumbnail`.
- **Width & size control**: `max_width` (`160..2048`, default `1080`); automatically steps JPEG quality down if needed to fit within Meta's `8 MiB` image limit and verifies with `CheckIGImage`.
- **Output & staging**: Write to a confined relative `.jpg` `output_path` under `--media-kit-dir` and/or set `auto_stage: true`.
- **Pure-Go alternative without `ffmpeg`**: Use `ig_publish` with `thumb_offset` (in milliseconds) to let Meta select the cover frame directly.

```sh
threads-instagram-mcp call media_extract_cover \
  --toolsets=media.prep,media \
  --args='{"path":"./reel.mp4","strategy":"middle","max_width":1080,"auto_stage":true}' \
  --json
```

## Pure-Go `PNG/WebP -> JPEG` (`convert_to_jpeg`)

Instagram single-image and carousel publishing requires baseline JPEG. On `media_stage`, pass `convert_to_jpeg: true` to normalize local or base64 `PNG` and `WebP` inputs in pure Go (zero `ffmpeg`, zero CGO):

- **Alpha compositing**: Transparent PNG/WebP pixels are composited cleanly onto solid white (`#FFFFFF`).
- **Decompression-bomb guard**: Checks headers via `DecodeConfig` before full pixel allocation, enforcing `<= 2048x2048`, `<= 16 MP`, and `<= 8 MiB` output JPEG size.
- **Transparency**: When conversion runs, `media_stage` populates `converted_from` (`image/png` or `image/webp`) alongside `content_type: "image/jpeg"`.

```json
{
  "path": "./graphic.png",
  "convert_to_jpeg": true
}
```

## Branded PDF Media Kit (`analytics_media_kit`)

`analytics_media_kit` (`insights` toolset, `ClassRead`) renders executive sponsorship Media Kits in pure Go (`github.com/go-pdf/fpdf`, zero CGO) when `format` is `"pdf"` or `"both"`:

- **Latin + Cyrillic fonts**: Ships gzip-embedded `IstokWeb` Regular and Bold TrueType fonts supporting both Latin and Cyrillic scripts out of the box (optional local `brand.font_path` override in local/daemon modes).
- **Brand customization (`brand`)**: `accent_hex` (`#RRGGBB` with WCAG AA auto-contrast text), `tagline`, `contact_email`, `website_url` (`https://`), `logo_path`, `page_size` (`A4` default or `Letter`), and `rate_card` (up to `10` deliverables).
- **Vector charts & thumbnails**: Renders vector demographic bar charts, 30d/90d format breakdowns, and optional top-post thumbnails (`include_thumbnails: true`).
- **MCP resource delivery**: Every rendered PDF is stored in a principal-scoped bounded LRU cache and returned as `pdf_resource_uri` (`threads-instagram-mcp://media-kit/{id}.pdf`, `application/pdf`), along with `pdf_bytes`, `pdf_pages`, and `pdf_sha256`.
- **Confined local export**: In `local` or `daemon` mode, pass a relative `.pdf` `output_path` to write atomically inside `--media-kit-dir` via `os.OpenRoot`.
- **`--mode=remote` security**: Local `output_path`, `brand.logo_path`, and `brand.font_path` are rejected before any filesystem or Meta API access. Remote clients retrieve the document via `threads-instagram-mcp://media-kit/{id}.pdf` or `include_pdf_base64: true` (capped at `2 MiB`).

```sh
threads-instagram-mcp call analytics_media_kit \
  --toolsets=insights \
  --args='{"creator_name":"EXAMPLE_CREATOR","format":"both","output_path":"kits/q4-kit.pdf","brand":{"accent_hex":"#0F172A","page_size":"A4"}}' \
  --media-kit-dir="$HOME/.threads-instagram-mcp/exports" \
  --json
```
