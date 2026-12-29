// Package pdf provides a pure-Go, CGO-free branded PDF Media Kit generator built on
// github.com/go-pdf/fpdf with gzip-embedded Latin+Cyrillic TrueType fonts, vector
// demographic bar charts, untrusted-content sanitization, os.OpenRoot local export,
// and a principal-scoped bounded LRU cache for MCP binary resources (STORY-31-04).
package pdf

import (
	"context"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/analytics"
)

const (
	// DefaultAccentHex is the default executive slate accent color.
	DefaultAccentHex = "#0F172A"
	// MaxRateCardItems caps sponsorship rate-card entries per PDF.
	MaxRateCardItems = 10
	// MaxPDFBase64Bytes is the 2 MiB ceiling for inline base64 PDF delivery.
	MaxPDFBase64Bytes = 2 << 20
	// MaxLogoBytes is the 4 MiB cap on local logo uploads.
	MaxLogoBytes = 4 << 20
	// MaxLogoDimension is the maximum pixel dimension for normalized logos.
	MaxLogoDimension = 512
)

var hexColorRe = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

// RateItem describes one sponsorship deliverable and rate on the optional Rate Card.
type RateItem struct {
	Deliverable string `json:"deliverable"`
	Price       string `json:"price"`
	Notes       string `json:"notes,omitempty"`
}

// BrandOptions customizes visual identity on the generated Media Kit PDF.
type BrandOptions struct {
	AccentHex        string     `json:"accent_hex,omitempty"`
	Tagline          string     `json:"tagline,omitempty"`
	ContactEmail     string     `json:"contact_email,omitempty"`
	WebsiteURL       string     `json:"website_url,omitempty"`
	LogoPath         string     `json:"logo_path,omitempty"`
	LogoJPEG         []byte     `json:"-"`
	RateCard         []RateItem `json:"rate_card,omitempty"`
	PageSize         string     `json:"page_size,omitempty"` // "A4" (default) | "Letter"
	FontOverridePath string     `json:"font_path,omitempty"`
}

// RenderInput carries the MediaKit data, brand options, and optional pre-fetched thumbnails.
type RenderInput struct {
	Kit        analytics.MediaKit
	Brand      BrandOptions
	Thumbnails map[string][]byte // keyed by RankedPost.ID; baseline JPEG bytes
}

// RenderMeta summarizes a rendered PDF document.
type RenderMeta struct {
	Pages  int    `json:"pdf_pages"`
	Bytes  int    `json:"pdf_bytes"`
	SHA256 string `json:"pdf_sha256"`
}

// Renderer renders a MediaKit into a PDF byte stream.
type Renderer interface {
	Name() string
	Render(ctx context.Context, in RenderInput, w io.Writer) (RenderMeta, error)
}

type rgb struct {
	r, g, b int
}

// ParseAccentHex validates a #RRGGBB hex string, falling back to DefaultAccentHex if empty.
func ParseAccentHex(raw string) (int, int, int, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		s = DefaultAccentHex
	}
	if !hexColorRe.MatchString(s) {
		return 0, 0, 0, false
	}
	rv, _ := strconv.ParseInt(s[1:3], 16, 32)
	gv, _ := strconv.ParseInt(s[3:5], 16, 32)
	bv, _ := strconv.ParseInt(s[5:7], 16, 32)
	return int(rv), int(gv), int(bv), true
}

// ContrastForeground returns white or dark slate text RGB achieving WCAG AA (>= 4.5:1)
// contrast against the given background color.
func ContrastForeground(bgR, bgG, bgB int) (int, int, int) {
	bgLum := relativeLuminance(bgR, bgG, bgB)
	whiteRatio := contrastRatio(1.0, bgLum)
	darkLum := relativeLuminance(15, 23, 42)
	darkRatio := contrastRatio(bgLum, darkLum)
	if whiteRatio >= darkRatio {
		return 255, 255, 255
	}
	return 15, 23, 42
}

func relativeLuminance(r, g, b int) float64 {
	lin := func(c int) float64 {
		v := float64(c) / 255.0
		if v <= 0.03928 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b)
}

func contrastRatio(l1, l2 float64) float64 {
	if l1 < l2 {
		l1, l2 = l2, l1
	}
	return (l1 + 0.05) / (l2 + 0.05)
}
