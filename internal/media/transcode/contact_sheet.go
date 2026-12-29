package transcode

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
)

const (
	// MinContactSheetCount is the minimum supported frame count for contact sheets.
	MinContactSheetCount = 4
	// MaxContactSheetCount is the maximum supported frame count for contact sheets.
	MaxContactSheetCount = 6

	defaultContactSheetTileWidth = 480
	minContactSheetTileWidth     = 160
	maxContactSheetTileWidth     = 640
	contactSheetPadding          = 8
	contactSheetTimeout          = 45 * time.Second
)

// ContactSheetRequest configures multi-frame contact-sheet extraction.
type ContactSheetRequest struct {
	InputPath  string
	Count      int          // required: 4..6 (2x2 for 4, 3x2 for 5..6)
	TileWidth  int          // optional; defaults to 480, clamped to [160, 640]
	MaxBytes   int64        // optional; defaults to media.MaxImageBytes (8 MiB)
	Mode       string       // optional; "remote" is hard-blocked (NFR-29-2)
	OnProgress ProgressFunc // optional; nil-safe
}

// ContactSheetTile describes one frame tile and its drawn timestamp label coordinates.
type ContactSheetTile struct {
	Index       int    `json:"index"`
	TimestampMS int64  `json:"timestamp_ms"`
	Label       string `json:"label"`
	X           int    `json:"x"`
	Y           int    `json:"y"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	LabelX      int    `json:"label_x"`
	LabelY      int    `json:"label_y"`
}

// ContactSheetResult holds the stitched contact-sheet JPEG path and grid metadata.
type ContactSheetResult struct {
	OutputPath string             `json:"-"`
	Width      int                `json:"width"`
	Height     int                `json:"height"`
	Columns    int                `json:"columns"`
	Rows       int                `json:"rows"`
	Count      int                `json:"count"`
	SizeBytes  int64              `json:"size_bytes"`
	Quality    int                `json:"quality"`
	Tiles      []ContactSheetTile `json:"tiles"`
	Cleanup    func() error       `json:"-"`
}

// ExtractContactSheet extracts a 4..6 frame contact-sheet preview JPEG using tc.
// Hard-blocked in remote mode (NFR-29-2).
func ExtractContactSheet(ctx context.Context, tc Transcoder, req ContactSheetRequest) (ContactSheetResult, error) {
	if strings.EqualFold(strings.TrimSpace(req.Mode), "remote") {
		return ContactSheetResult{}, errs.InvalidArgument("contact_sheet_count", "contact sheet extraction is not allowed in remote mode")
	}
	if req.Count < MinContactSheetCount || req.Count > MaxContactSheetCount {
		return ContactSheetResult{}, errs.InvalidArgument("contact_sheet_count", "contact_sheet_count must be between 4 and 6")
	}
	if tc == nil {
		return ContactSheetResult{}, ffmpegUnavailableErr("not_found", "Install ffmpeg to generate multi-frame cover contact sheets.")
	}
	cli, ok := tc.(*FFmpegCLI)
	if !ok {
		caps := tc.Capabilities(ctx)
		reason := caps.DisabledReason
		if reason == "" {
			reason = "not_found"
		}
		return ContactSheetResult{}, ffmpegUnavailableErr(reason, "Install ffmpeg to generate multi-frame cover contact sheets.")
	}
	return cli.ExtractContactSheet(ctx, req)
}

// ExtractContactSheet samples req.Count evenly spaced frames (4..6) from a local
// video, stitches them into a 2x2 (4 frames) or 3x2 (5-6 frames) grid with crisp
// 5x7 bitmap timestamp labels in pure Go, and verifies the resulting JPEG is
// <= MaxBytes (default 8 MiB) via media.CheckIGImage.
func (f *FFmpegCLI) ExtractContactSheet(ctx context.Context, req ContactSheetRequest) (ContactSheetResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.EqualFold(strings.TrimSpace(req.Mode), "remote") || strings.EqualFold(strings.TrimSpace(f.cfg.Mode), "remote") {
		return ContactSheetResult{}, errs.InvalidArgument("contact_sheet_count", "contact sheet extraction is not allowed in remote mode")
	}
	if req.Count < MinContactSheetCount || req.Count > MaxContactSheetCount {
		return ContactSheetResult{}, errs.InvalidArgument("contact_sheet_count", "contact_sheet_count must be between 4 and 6")
	}

	abs, _, err := validateLocalRegularFile(req.InputPath, media.MaxVideoBytes)
	if err != nil {
		return ContactSheetResult{}, err
	}

	tileWidth := req.TileWidth
	if tileWidth <= 0 {
		tileWidth = defaultContactSheetTileWidth
	}
	if tileWidth < minContactSheetTileWidth {
		tileWidth = minContactSheetTileWidth
	}
	if tileWidth > maxContactSheetTileWidth {
		tileWidth = maxContactSheetTileWidth
	}

	maxBytes := req.MaxBytes
	if maxBytes <= 0 {
		maxBytes = media.MaxImageBytes
	}

	caps := f.Capabilities(ctx)
	if !caps.Available {
		return ContactSheetResult{}, ffmpegUnavailableErr(caps.DisabledReason, "Install ffmpeg to generate multi-frame cover contact sheets.")
	}

	select {
	case f.sem <- struct{}{}:
		defer func() { <-f.sem }()
	case <-ctx.Done():
		return ContactSheetResult{}, ctx.Err()
	}

	inProbe, err := f.Probe(ctx, abs)
	if err != nil {
		return ContactSheetResult{}, err
	}

	timestamps := ComputeContactSheetTimestamps(inProbe.Duration, req.Count)

	jobDir, err := newConfinedJobDir(f.cfg.WorkDir)
	if err != nil {
		return ContactSheetResult{}, errs.New(errs.CodeInternal, fmt.Sprintf("unable to create contact-sheet scratch directory: %v", err))
	}
	success := false
	defer func() {
		if !success {
			_ = jobDir.Cleanup()
		}
	}()

	runCtx, cancel := context.WithTimeout(ctx, contactSheetTimeout)
	defer cancel()

	frames := make([]image.Image, 0, len(timestamps))
	for i, ts := range timestamps {
		if req.OnProgress != nil {
			req.OnProgress(ctx, float64(i), float64(len(timestamps)+1), fmt.Sprintf("extracting frame %d/%d", i+1, len(timestamps)))
		}
		frameName := fmt.Sprintf("frame_%d.jpg", i)
		framePath := jobDir.Path(frameName)
		args := buildContactSheetFrameArgs(abs, framePath, ts, tileWidth)
		_, stderr, runErr := f.runner.Run(runCtx, caps.FFmpegPath, args, nil)
		if runErr != nil {
			return ContactSheetResult{}, errs.New(
				errs.CodeMediaInvalid,
				fmt.Sprintf("ffmpeg contact-sheet frame %d failed: %s (%v)", i+1, strings.TrimSpace(string(stderr)), runErr),
			)
		}
		rawFrame, rErr := jobDir.ReadConfinedBytes(frameName, media.MaxImageBytes)
		if rErr != nil {
			return ContactSheetResult{}, errs.New(errs.CodeInternal, fmt.Sprintf("unable to read extracted frame %d: %v", i+1, rErr))
		}
		img, dErr := jpeg.Decode(bytes.NewReader(rawFrame))
		if dErr != nil {
			return ContactSheetResult{}, errs.New(errs.CodeMediaInvalid, fmt.Sprintf("unable to decode extracted frame %d: %v", i+1, dErr))
		}
		frames = append(frames, img)
	}

	canvas, cols, rows, tiles := stitchContactSheet(frames, timestamps)

	jpegBytes, usedQuality, err := encodeContactSheetJPEG(canvas, maxBytes)
	if err != nil {
		return ContactSheetResult{}, err
	}

	if err := media.CheckIGImage(jpegBytes[:min(len(jpegBytes), 32)], "image/jpeg"); err != nil {
		return ContactSheetResult{}, err
	}

	outPath := jobDir.Path("contact_sheet.jpg")
	if err := os.WriteFile(outPath, jpegBytes, 0o600); err != nil {
		return ContactSheetResult{}, errs.New(errs.CodeInternal, fmt.Sprintf("unable to write contact sheet JPEG: %v", err))
	}

	if req.OnProgress != nil {
		req.OnProgress(ctx, float64(len(timestamps)+1), float64(len(timestamps)+1), "contact sheet ready")
	}

	success = true
	return ContactSheetResult{
		OutputPath: outPath,
		Width:      canvas.Bounds().Dx(),
		Height:     canvas.Bounds().Dy(),
		Columns:    cols,
		Rows:       rows,
		Count:      len(tiles),
		SizeBytes:  int64(len(jpegBytes)),
		Quality:    usedQuality,
		Tiles:      tiles,
		Cleanup:    jobDir.Cleanup,
	}, nil
}

// ComputeContactSheetTimestamps returns count evenly spaced frame timestamps
// across duration, clamped to [0, max(0, duration-100ms)].
func ComputeContactSheetTimestamps(duration time.Duration, count int) []time.Duration {
	if count <= 0 {
		return []time.Duration{}
	}
	out := make([]time.Duration, count)
	if duration <= 0 {
		return out
	}
	maxOff := max(duration-100*time.Millisecond, 0)
	for i := range count {
		off := time.Duration(int64(duration) * int64(i+1) / int64(count+1))
		if off > maxOff {
			off = maxOff
		}
		if off < 0 {
			off = 0
		}
		out[i] = off
	}
	return out
}

func contactSheetGridDims(count int) (cols, rows int) {
	if count <= 4 {
		return 2, 2
	}
	return 3, 2
}

func buildContactSheetFrameArgs(absInput, outPath string, offset time.Duration, tileWidth int) []string {
	vf := fmt.Sprintf("scale='min(%d,iw)':-2,setsar=1", tileWidth)
	return []string{
		"-nostdin", "-hide_banner", "-loglevel", "error",
		"-ss", fmt.Sprintf("%.3f", offset.Seconds()),
		"-protocol_whitelist", "file",
		"-i", fileInputArg(absInput),
		"-frames:v", "1",
		"-vf", vf,
		"-q:v", "3",
		"-f", "image2",
		"-vcodec", "mjpeg",
		"-y", outPath,
	}
}

func stitchContactSheet(frames []image.Image, timestamps []time.Duration) (*image.RGBA, int, int, []ContactSheetTile) {
	cols, rows := contactSheetGridDims(len(frames))
	tileW := frames[0].Bounds().Dx()
	tileH := frames[0].Bounds().Dy()
	if tileW < 1 {
		tileW = 1
	}
	if tileH < 1 {
		tileH = 1
	}

	pad := contactSheetPadding
	canvasW := cols*tileW + (cols+1)*pad
	canvasH := rows*tileH + (rows+1)*pad

	canvas := image.NewRGBA(image.Rect(0, 0, canvasW, canvasH))
	draw.Draw(canvas, canvas.Bounds(), &image.Uniform{C: color.RGBA{R: 15, G: 23, B: 42, A: 255}}, image.Point{}, draw.Src)

	tiles := make([]ContactSheetTile, 0, len(frames))
	for i, frame := range frames {
		col := i % cols
		row := i / cols
		tileX := pad + col*(tileW+pad)
		tileY := pad + row*(tileH+pad)

		dstRect := image.Rect(tileX, tileY, tileX+tileW, tileY+tileH)
		drawTileFitted(canvas, dstRect, frame)

		var ts time.Duration
		if i < len(timestamps) {
			ts = timestamps[i]
		}
		label := formatTimestampLabel(ts)
		scale := 2
		if tileW < 120 || tileH < 40 {
			scale = 1
		}
		labelX, labelY := drawTimestampBadge(canvas, tileX, tileY, tileW, tileH, label, scale)

		tiles = append(tiles, ContactSheetTile{
			Index:       i,
			TimestampMS: ts.Milliseconds(),
			Label:       label,
			X:           tileX,
			Y:           tileY,
			Width:       tileW,
			Height:      tileH,
			LabelX:      labelX,
			LabelY:      labelY,
		})
	}
	return canvas, cols, rows, tiles
}

func drawTileFitted(dst *image.RGBA, dstRect image.Rectangle, src image.Image) {
	sb := src.Bounds()
	if sb.Dx() == dstRect.Dx() && sb.Dy() == dstRect.Dy() {
		draw.Draw(dst, dstRect, src, sb.Min, draw.Src)
		return
	}
	sw, sh := sb.Dx(), sb.Dy()
	dw, dh := dstRect.Dx(), dstRect.Dy()
	for y := range dh {
		srcY := sb.Min.Y + (y*sh)/dh
		for x := range dw {
			srcX := sb.Min.X + (x*sw)/dw
			dst.Set(dstRect.Min.X+x, dstRect.Min.Y+y, src.At(srcX, srcY))
		}
	}
}

func encodeContactSheetJPEG(img image.Image, maxBytes int64) ([]byte, int, error) {
	qualities := []int{85, 70, 55}
	var lastLen int64
	for _, q := range qualities {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: q}); err != nil {
			return nil, 0, errs.New(errs.CodeInternal, fmt.Sprintf("unable to encode contact sheet JPEG: %v", err))
		}
		lastLen = int64(buf.Len())
		if lastLen <= maxBytes {
			return buf.Bytes(), q, nil
		}
	}
	return nil, 0, errs.New(
		errs.CodeMediaInvalid,
		fmt.Sprintf("contact sheet JPEG (%d bytes) exceeds limit %d bytes even at lowest quality", lastLen, maxBytes),
		errs.WithDetails{"constraint": "bytes", "limit": maxBytes, "actual": lastLen},
	)
}

func formatTimestampLabel(d time.Duration) string {
	totalSec := int(d / time.Second)
	if totalSec < 0 {
		totalSec = 0
	}
	h := totalSec / 3600
	m := (totalSec % 3600) / 60
	s := totalSec % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}

// 5x7 monochrome bitmap glyphs for timestamp labels ('0'-'9' and ':').
var bitmapFont5x7 = map[rune][7]uint8{
	'0': {0b01110, 0b10001, 0b10011, 0b10101, 0b11001, 0b10001, 0b01110},
	'1': {0b00100, 0b01100, 0b00100, 0b00100, 0b00100, 0b00100, 0b01110},
	'2': {0b01110, 0b10001, 0b00001, 0b00010, 0b00100, 0b01000, 0b11111},
	'3': {0b11110, 0b00001, 0b00001, 0b01110, 0b00001, 0b00001, 0b11110},
	'4': {0b00010, 0b00110, 0b01010, 0b10010, 0b11111, 0b00010, 0b00010},
	'5': {0b11111, 0b10000, 0b11110, 0b00001, 0b00001, 0b10001, 0b01110},
	'6': {0b00110, 0b01000, 0b10000, 0b11110, 0b10001, 0b10001, 0b01110},
	'7': {0b11111, 0b00001, 0b00010, 0b00100, 0b01000, 0b01000, 0b01000},
	'8': {0b01110, 0b10001, 0b10001, 0b01110, 0b10001, 0b10001, 0b01110},
	'9': {0b01110, 0b10001, 0b10001, 0b01111, 0b00001, 0b00010, 0b01100},
	':': {0b00000, 0b00100, 0b00100, 0b00000, 0b00100, 0b00100, 0b00000},
}

func drawTimestampBadge(dst *image.RGBA, tileX, tileY, tileW, tileH int, label string, scale int) (labelX, labelY int) {
	if scale < 1 {
		scale = 1
	}
	charW := 5 * scale
	charH := 7 * scale
	gap := 1 * scale
	padX := 3 * scale
	padY := 2 * scale

	runes := []rune(label)
	textW := len(runes)*charW + max(0, len(runes)-1)*gap
	badgeW := textW + 2*padX
	badgeH := charH + 2*padY

	margin := 4 * scale
	if margin+badgeW > tileW {
		margin = 0
	}
	badgeX := tileX + margin
	badgeY := tileY + tileH - badgeH - margin
	if badgeY < tileY {
		badgeY = tileY
	}

	bg := color.RGBA{R: 15, G: 23, B: 42, A: 255}
	fg := color.RGBA{R: 255, G: 255, B: 255, A: 255}

	badgeRect := image.Rect(badgeX, badgeY, min(badgeX+badgeW, tileX+tileW), min(badgeY+badgeH, tileY+tileH))
	draw.Draw(dst, badgeRect, &image.Uniform{C: bg}, image.Point{}, draw.Src)

	cursorX := badgeX + padX
	cursorY := badgeY + padY
	for _, r := range runes {
		glyph, ok := bitmapFont5x7[r]
		if ok {
			for row := range 7 {
				bits := glyph[row]
				for col := range 5 {
					if (bits>>(4-col))&1 == 0 {
						continue
					}
					for sy := range scale {
						for sx := range scale {
							px := cursorX + col*scale + sx
							py := cursorY + row*scale + sy
							if px >= tileX && px < tileX+tileW && py >= tileY && py < tileY+tileH {
								dst.SetRGBA(px, py, fg)
							}
						}
					}
				}
			}
		}
		cursorX += charW + gap
	}
	return badgeX, badgeY
}

// ContactSheetCommandHint returns a copy-pasteable advisory description for dry_run output.
func ContactSheetCommandHint(inputPath string, count int) string {
	cols, rows := contactSheetGridDims(count)
	return fmt.Sprintf("Extract %d evenly spaced frames from %s and stitch into a %dx%d contact sheet JPEG (<= 8 MiB).", count, strconv.Quote(inputPath), cols, rows)
}
