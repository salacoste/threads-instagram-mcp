package pdf

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"sync"

	"golang.org/x/image/webp"

	"github.com/salacoste/threads-instagram-mcp/internal/analytics"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/netguard"
)

const (
	maxImageDim         = 2048
	maxImagePixels      = 4_194_304 // 2048x2048 bomb guard
	maxThumbnailBytes   = 4 << 20
	maxThumbnails       = 5
	thumbFetchConc      = 4
	normalizedJPEGQual  = 82
)

// NormalizeJPEG decodes JPEG, PNG, or WebP bytes with a DecodeConfig decompression-bomb
// guard, composites alpha onto white, downsamples if larger than maxDim, and encodes
// baseline RGB JPEG bytes suitable for native PDF /DCTDecode embedding.
func NormalizeJPEG(raw []byte, maxDim int) ([]byte, error) {
	if len(raw) < 12 {
		return nil, errs.New(errs.CodeMediaInvalid, "image payload is empty or truncated")
	}
	if maxDim <= 0 || maxDim > maxImageDim {
		maxDim = maxImageDim
	}

	var (
		cfg image.Config
		img image.Image
		err error
	)
	switch {
	case raw[0] == 0xFF && raw[1] == 0xD8 && raw[2] == 0xFF:
		cfg, err = jpeg.DecodeConfig(bytes.NewReader(raw))
		if err == nil {
			if err = checkImageBomb(cfg); err == nil {
				img, err = jpeg.Decode(bytes.NewReader(raw))
			}
		}
	case bytes.Equal(raw[:8], []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}):
		cfg, err = png.DecodeConfig(bytes.NewReader(raw))
		if err == nil {
			if err = checkImageBomb(cfg); err == nil {
				img, err = png.Decode(bytes.NewReader(raw))
			}
		}
	case bytes.Equal(raw[:4], []byte("RIFF")) && bytes.Equal(raw[8:12], []byte("WEBP")):
		cfg, err = webp.DecodeConfig(bytes.NewReader(raw))
		if err == nil {
			if err = checkImageBomb(cfg); err == nil {
				img, err = webp.Decode(bytes.NewReader(raw))
			}
		}
	default:
		return nil, errs.New(errs.CodeMediaInvalid, "unsupported image format; expected JPEG, PNG, or WebP")
	}
	if err != nil {
		return nil, errs.New(errs.CodeMediaInvalid, fmt.Sprintf("unable to decode image for PDF: %v", err))
	}

	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	dstW, dstH := w, h
	if dstW > maxDim || dstH > maxDim {
		if dstW >= dstH {
			dstH = max(1, (dstH*maxDim)/dstW)
			dstW = maxDim
		} else {
			dstW = max(1, (dstW*maxDim)/dstH)
			dstH = maxDim
		}
	}

	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	draw.Draw(dst, dst.Bounds(), &image.Uniform{C: color.RGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}}, image.Point{}, draw.Src)
	if dstW == w && dstH == h {
		draw.Draw(dst, dst.Bounds(), img, bounds.Min, draw.Over)
	} else {
		// Simple nearest/box downsample without extra dependencies.
		for y := range dstH {
			srcY := bounds.Min.Y + (y*h)/dstH
			for x := range dstW {
				srcX := bounds.Min.X + (x*w)/dstW
				c := img.At(srcX, srcY)
				rgba := color.RGBAModel.Convert(c).(color.RGBA)
				if rgba.A == 0xFF {
					dst.SetRGBA(x, y, rgba)
				} else if rgba.A > 0 {
					// Alpha composite over white (0xFF).
					dst.SetRGBA(x, y, color.RGBA{
						R: blendOverWhite(rgba.R, rgba.A),
						G: blendOverWhite(rgba.G, rgba.A),
						B: blendOverWhite(rgba.B, rgba.A),
						A: 0xFF,
					})
				}
			}
		}
	}

	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: normalizedJPEGQual}); err != nil {
		return nil, errs.New(errs.CodeInternal, fmt.Sprintf("unable to encode JPEG for PDF: %v", err))
	}
	return out.Bytes(), nil
}

func blendOverWhite(ch, alpha uint8) uint8 {
	a := float64(alpha) / 255.0
	v := float64(ch)*a + 255.0*(1.0-a)
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v)
}

func checkImageBomb(cfg image.Config) error {
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return errs.New(errs.CodeMediaInvalid, "image has invalid dimensions")
	}
	if cfg.Width > maxImageDim || cfg.Height > maxImageDim {
		return errs.New(errs.CodeMediaInvalid, fmt.Sprintf("image dimensions %dx%d exceed %dx%d limit", cfg.Width, cfg.Height, maxImageDim, maxImageDim))
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxImagePixels {
		return errs.New(errs.CodeMediaInvalid, "image exceeds 4 MP PDF bomb guard")
	}
	return nil
}

// FetchThumbnails fetches up to 5 HTTPS post thumbnails via a netguard-protected
// HTTP client (<= 4 MiB each, 4-way concurrency) and normalizes them to JPEG.
// Individual fetch errors are silently skipped so PDF generation never fails on a broken CDN image.
func FetchThumbnails(ctx context.Context, posts []analytics.RankedPost, urls map[string]string, client *http.Client) map[string][]byte {
	if len(posts) == 0 || len(urls) == 0 {
		return nil
	}
	if client == nil {
		client = netguard.NewClient(netguard.WithMaxBytes(maxThumbnailBytes + 1))
	}

	type job struct {
		postID string
		url    string
	}
	jobs := make([]job, 0, min(len(posts), maxThumbnails))
	for _, p := range posts {
		if len(jobs) >= maxThumbnails {
			break
		}
		rawURL, ok := urls[p.ID]
		if !ok {
			continue
		}
		cleanURL, valid := ValidateHTTPSURL(rawURL)
		if !valid {
			continue
		}
		jobs = append(jobs, job{postID: p.ID, url: cleanURL})
	}
	if len(jobs) == 0 {
		return nil
	}

	var (
		mu  sync.Mutex
		out = make(map[string][]byte, len(jobs))
		sem = make(chan struct{}, thumbFetchConc)
		wg  sync.WaitGroup
	)

	for _, j := range jobs {
		wg.Add(1)
		go func(j job) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, j.url, nil)
			if err != nil {
				return
			}
			resp, err := client.Do(req)
			if err != nil {
				return
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != http.StatusOK {
				return
			}
			body, err := io.ReadAll(io.LimitReader(resp.Body, maxThumbnailBytes+1))
			if err != nil || int64(len(body)) > maxThumbnailBytes {
				return
			}
			norm, err := NormalizeJPEG(body, 640)
			if err != nil {
				return
			}
			mu.Lock()
			out[j.postID] = norm
			mu.Unlock()
		}(j)
	}
	wg.Wait()
	return out
}
