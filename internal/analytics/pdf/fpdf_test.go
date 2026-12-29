package pdf

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/analytics"
)

func sampleMediaKit() analytics.MediaKit {
	return analytics.MediaKit{
		CreatorName:     "Анна Соколова / Anna Studio",
		GeneratedAt:     time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC).Format(time.RFC3339),
		TotalFollowers:  128450,
		TotalMediaCount: 342,
		Accounts: []analytics.MediaKitAccountSummary{
			{
				AccountID:            "acc_ig_1",
				Username:             "anna_creates",
				Platform:             "instagram",
				FollowersCount:       98450,
				MediaCount:           210,
				AvgEngagementRate30d: 0.0642,
				AvgEngagementRate90d: 0.0581,
				Demographics: &analytics.Demographics{
					Age:     []analytics.DemographicBucket{{Key: "25-34", Value: 480, SharePct: 48.0}, {Key: "18-24", Value: 320, SharePct: 32.0}},
					Gender:  []analytics.DemographicBucket{{Key: "F", Value: 640, SharePct: 64.0}, {Key: "M", Value: 360, SharePct: 36.0}},
					Country: []analytics.DemographicBucket{{Key: "US", Value: 420, SharePct: 42.0}, {Key: "DE", Value: 180, SharePct: 18.0}},
					City:    []analytics.DemographicBucket{{Key: "New York", Value: 150, SharePct: 15.0}},
				},
				Stats30d: []analytics.FormatStats{
					{Format: "REELS", Count: 12, AvgViewsOrReach: 45200, AvgInteractions: 2910, AvgEngagementRate: 0.0644},
					{Format: "CAROUSEL", Count: 6, AvgViewsOrReach: 18400, AvgInteractions: 1120, AvgEngagementRate: 0.0609},
				},
				Stats90d: []analytics.FormatStats{
					{Format: "REELS", Count: 34, AvgViewsOrReach: 41000, AvgInteractions: 2450, AvgEngagementRate: 0.0598},
				},
			},
			{
				AccountID:            "acc_th_1",
				Username:             "anna_threads",
				Platform:             "threads",
				FollowersCount:       30000,
				MediaCount:           132,
				AvgEngagementRate30d: 0.0410,
				AvgEngagementRate90d: 0.0395,
				Demographics: &analytics.Demographics{
					PrivacyFloorNote: "Audience demographics require at least 100 followers (Meta privacy floor).",
				},
			},
		},
		TopPosts: []analytics.RankedPost{
			{
				ID:             "post_1",
				Platform:       "instagram",
				Format:         "REELS",
				Permalink:      "https://www.instagram.com/reel/EXAMPLE1/",
				Caption:        "<untrusted-content source=\"meta\">Медиакит — 2026, ₽/€ \u202eINJECTED_BIDI (parens) \\ %</untrusted-content>",
				ViewsOrReach:   82400,
				Interactions:   5410,
				EngagementRate: 0.0657,
			},
			{
				ID:             "post_2",
				Platform:       "threads",
				Format:         "TEXT",
				Permalink:      "javascript:alert(1)", // unsafe scheme must be dropped!
				Caption:        "Behind the scenes workflow",
				ViewsOrReach:   21000,
				Interactions:   980,
				EngagementRate: 0.0467,
			},
		},
	}
}

func samplePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, color.NRGBA{R: 225, G: 48, B: 108, A: 200})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func TestFPDFRenderer_DeterministicStructureAndSecurity(t *testing.T) {
	logoJPEG, err := NormalizeJPEG(samplePNG(t, 64, 64), MaxLogoDimension)
	if err != nil {
		t.Fatalf("NormalizeJPEG logo: %v", err)
	}
	thumbJPEG, err := NormalizeJPEG(samplePNG(t, 128, 128), 640)
	if err != nil {
		t.Fatalf("NormalizeJPEG thumb: %v", err)
	}

	in := RenderInput{
		Kit: sampleMediaKit(),
		Brand: BrandOptions{
			AccentHex:    "#E1306C",
			Tagline:      "Медиакит — 2026 • Brand Partnerships ($ / € / £ / ¥ / ₽)",
			ContactEmail: "partnerships@example.com",
			WebsiteURL:   "https://example.com/media-kit",
			LogoJPEG:     logoJPEG,
			PageSize:     "A4",
			RateCard: []RateItem{
				{Deliverable: "1x Instagram Reel + Story Link", Price: "$1,500 / €1,400 / ₽120,000", Notes: "Includes 30d usage rights"},
				{Deliverable: "Threads Series (3 Posts)", Price: "$750", Notes: "Organic brand integration"},
			},
		},
		Thumbnails: map[string][]byte{
			"post_1": thumbJPEG,
		},
	}

	r := NewFPDFRenderer()
	var buf1, buf2 bytes.Buffer
	meta1, err := r.Render(context.Background(), in, &buf1)
	if err != nil {
		t.Fatalf("Render #1: %v", err)
	}
	meta2, err := r.Render(context.Background(), in, &buf2)
	if err != nil {
		t.Fatalf("Render #2: %v", err)
	}

	if meta1.SHA256 != meta2.SHA256 || !bytes.Equal(buf1.Bytes(), buf2.Bytes()) {
		t.Fatalf("expected deterministic PDF output, got sha1=%s sha2=%s", meta1.SHA256, meta2.SHA256)
	}
	if meta1.Pages < 2 {
		t.Fatalf("Pages = %d, want >= 2", meta1.Pages)
	}

	raw := buf1.String()
	if !strings.HasPrefix(raw, "%PDF-1.") {
		t.Fatal("missing %PDF-1. header")
	}
	if !strings.Contains(raw, "%%EOF") {
		t.Fatal("missing PDF EOF trailer")
	}
	// Embedded TrueType subset CIDFont + ToUnicode CMap.
	if !strings.Contains(raw, "/CIDFontType2") || !strings.Contains(raw, "/ToUnicode") {
		t.Fatal("expected embedded TrueType CIDFontType2 and ToUnicode CMap")
	}
	// Native JPEG embedding via /DCTDecode.
	if !strings.Contains(raw, "/Subtype /Image") || !strings.Contains(raw, "/Filter /DCTDecode") {
		t.Fatal("expected /Subtype /Image and /Filter /DCTDecode for logo/thumbnail")
	}
	// Safe https:// URI link present; unsafe javascript: URI absent.
	if !strings.Contains(raw, "https://www.instagram.com/reel/EXAMPLE1/") {
		t.Fatal("expected https permalink /URI annotation")
	}
	if strings.Contains(raw, "javascript:alert") {
		t.Fatal("unsafe javascript: URI leaked into PDF")
	}
	if strings.Contains(raw, "<untrusted-content") {
		t.Fatal("raw <untrusted-content> wrapper tag leaked into PDF")
	}
}

func TestSanitizePDFText_StripsBidiTagsAndEmoji(t *testing.T) {
	in := "<untrusted-content source=\"meta\">Привет \u202eмир 🔥 ₽ €</untrusted-content>"
	got := SanitizePDFText(in, 100)
	if strings.Contains(got, "<untrusted-content") || strings.ContainsRune(got, '\u202e') || strings.ContainsRune(got, '🔥') {
		t.Fatalf("SanitizePDFText did not strip unsafe/non-BMP chars: %q", got)
	}
	if !strings.Contains(got, "Привет") || !strings.Contains(got, "₽") || !strings.Contains(got, "€") {
		t.Fatalf("SanitizePDFText stripped valid Cyrillic/currency: %q", got)
	}
}

func TestContrastForeground_WCAGAA(t *testing.T) {
	// Dark background -> white foreground.
	r, g, b := ContrastForeground(15, 23, 42)
	if r != 255 || g != 255 || b != 255 {
		t.Fatalf("dark bg expected white fg, got (%d,%d,%d)", r, g, b)
	}
	// Light background -> dark slate foreground.
	r2, g2, b2 := ContrastForeground(250, 250, 250)
	if r2 != 15 || g2 != 23 || b2 != 42 {
		t.Fatalf("light bg expected dark fg, got (%d,%d,%d)", r2, g2, b2)
	}
}
