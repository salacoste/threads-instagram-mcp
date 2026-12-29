# Media Preparation & Branded PDF Media Kit

*Читать на русском: [media-prep-pdf.ru.md](media-prep-pdf.ru.md)*

`threads-instagram-mcp` (`v1.6.0`) adds optional external `ffmpeg`/`ffprobe` video preparation (`media.prep` toolset, including hardware H.264 acceleration and contact sheets), pure-Go `PNG/WebP -> JPEG` image conversion on `media_stage`, and a branded PDF Media Kit generator inside `analytics_media_kit` (pure-Go `fpdf` with `<config_dir>/media-kit.yaml` defaults and custom TTF override, plus opt-in Typst).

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
- **Hardware H.264 acceleration with automatic fallback (`--ffmpeg-hwaccel=none|auto`)**: Defaults to deterministic software `libx264` (`none`). Passing `--ffmpeg-hwaccel=auto` (or `allow_hwaccel: true`) selects `h264_videotoolbox` on Apple Silicon / macOS or `h264_nvenc` on Linux/Windows when present in `ffmpeg`, and automatically retries once with `libx264` on any non-zero hardware encoder exit (recording `encoder_used: "libx264"` and a notice in `warnings[]`).
- **Fast remux (`fast_remux: true`)**: Remuxes already-compliant H.264/AAC inputs without re-encoding, saving CPU and time.
- **MCP progress notifications**: Emits throttled `notifications/progress` updates parsed from `ffmpeg -progress pipe:1` (`~500 ms` / `>= 2%` delta).
- **Bomb & size guards**: Rejects inputs over `30` minutes or `16 MP` (`4096x4096`) via `ffprobe` before transcoding, runs inside a `0700` scratch directory, and enforces optional `max_output_bytes`.
- **Confined export & staging**: Set `output_path` to a relative `.mp4` path under `--media-kit-dir` (confined via `os.OpenRoot`), and pass `auto_stage: true` to receive `staged_media_id` and `staged_url` immediately.

```sh
threads-instagram-mcp call media_prepare_video \
  --toolsets=media.prep,media \
  --ffmpeg-hwaccel=auto \
  --args='{"path":"./clip.mov","target":"ig_reel","aspect_mode":"pad_blur","fast_remux":true,"auto_stage":true}' \
  --dry-run --json
```

## `media_extract_cover` (JPEG Cover Frames & Contact Sheets)

`media_extract_cover` (`ClassLocal`, idempotent) extracts a single Meta-compliant baseline RGB JPEG cover frame (`<= 8 MiB`) or a multi-frame JPEG contact sheet from a local video:

- **Strategies (`strategy`)**: `offset` (default, uses `timestamp_ms`), `start`, `middle`, or `thumbnail`.
- **Width & size control**: `max_width` (`160..2048`, default `1080`); automatically steps JPEG quality down if needed to fit within Meta's `8 MiB` image limit and verifies with `CheckIGImage`.
- **Multi-frame contact sheets (`contact_sheet_count=4..6`)**: Samples `4..6` evenly spaced frames and stitches them into a `2x2` (4 frames) or `3x2` (5–6 frames) JPEG contact sheet (`<= 8 MiB`) with pure-Go `5x7` bitmap timestamp overlays and `tiles[]` metadata. **Mutually exclusive with `auto_stage: true`** (rejected if both are provided) and hard-blocked in `--mode=remote`.
- **Output & staging**: Write to a confined relative `.jpg` `output_path` under `--media-kit-dir` and/or set `auto_stage: true` (single-frame mode only).
- **Pure-Go alternative without `ffmpeg`**: Use `ig_publish` with `thumb_offset` (in milliseconds) to let Meta select the cover frame directly.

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

`analytics_media_kit` (`insights` toolset, `ClassRead`) renders executive sponsorship Media Kits in pure Go (`github.com/go-pdf/fpdf`, zero CGO by default) or via the opt-in external Typst renderer when `format` is `"pdf"` or `"both"`:

- **Latin + Cyrillic fonts & custom `.ttf` override**: Ships gzip-embedded `IstokWeb` Regular and Bold TrueType fonts supporting both Latin and Cyrillic scripts out of the box. In `local` or `daemon` mode, pass a local `.ttf` file via `brand.font_override_path` (validated as a regular TrueType file `<= 12 MiB`; hard-blocked in `--mode=remote`).
- **Persisted `<config_dir>/media-kit.yaml` defaults**: Place an optional `media-kit.yaml` (`<= 256 KiB`, strict schema) inside your server `<config_dir>` to persist default `accent_hex`, `tagline`, `contact_email`, `website_url`, `logo_path`, `page_size`, `font_override_path`, and `rate_card` for both `analytics_media_kit` and Web Studio 1-click PDF downloads. Per-call `brand` fields override persisted defaults.
- **Brand customization (`brand`)**: `accent_hex` (`#RRGGBB` with WCAG AA auto-contrast text), `tagline`, `contact_email`, `website_url` (`https://`), `logo_path`, `page_size` (`A4` default or `Letter`), and `rate_card` (up to `10` deliverables).
- **Opt-in external Typst renderer (`--pdf-renderer=typst`)**: Default `--pdf-renderer=fpdf` keeps zero external dependencies. Passing `--pdf-renderer=typst` (with optional absolute `--typst-path=PATH`) compiles the embedded template via `typst compile --root <jobDir> template.typ out.pdf` inside an isolated `0700` job directory (`30s` timeout, `32 MiB` PDF cap). All untrusted Meta text is serialized strictly to `data.json` and read via `json("data.json")` (never interpolated into `.typ` source, preventing template injection). Hard-blocked in `--mode=remote`.
- **Vector charts & thumbnails**: Renders vector demographic bar charts, 30d/90d format breakdowns, and optional top-post thumbnails (`include_thumbnails: true`).
- **MCP resource delivery**: Every rendered PDF is stored in a principal-scoped bounded LRU cache and returned as `pdf_resource_uri` (`threads-instagram-mcp://media-kit/{id}.pdf`, `application/pdf`), along with `pdf_bytes`, `pdf_pages`, and `pdf_sha256`.
- **Confined local export**: In `local` or `daemon` mode, pass a relative `.pdf` `output_path` to write atomically inside `--media-kit-dir` via `os.OpenRoot`.
- **`--mode=remote` security**: Local `output_path`, `brand.logo_path`, `brand.font_override_path` (including inside `media-kit.yaml`), and `--pdf-renderer=typst` are hard-blocked before any filesystem or Meta API access. Remote clients retrieve the pure-Go PDF via `threads-instagram-mcp://media-kit/{id}.pdf` or `include_pdf_base64: true` (capped at `2 MiB`).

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
