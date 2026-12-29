package webui_test

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/webui"
)

func TestWebUI_TokensParity(t *testing.T) {
	siteTokens, err := os.ReadFile(filepath.Join("..", "..", "site", "assets", "tokens.css"))
	if err != nil {
		t.Fatalf("read site/assets/tokens.css: %v", err)
	}
	webuiTokens, err := os.ReadFile(filepath.Join("static", "tokens.css"))
	if err != nil {
		t.Fatalf("read internal/webui/static/tokens.css: %v", err)
	}
	if !bytes.Equal(siteTokens, webuiTokens) {
		t.Fatalf("internal/webui/static/tokens.css has drifted from site/assets/tokens.css (len %d vs %d)", len(webuiTokens), len(siteTokens))
	}
}

func TestWebUI_GzipBudget(t *testing.T) {
	rawTotal, gzipTotal, err := webui.TotalGzippedBytes()
	if err != nil {
		t.Fatalf("TotalGzippedBytes: %v", err)
	}
	t.Logf("Web Studio embedded static assets: raw=%d bytes, gzip=%d bytes (budget=%d bytes)",
		rawTotal, gzipTotal, webui.MaxGzippedStaticBytes)
	if gzipTotal <= 0 {
		t.Fatalf("expected non-empty embedded static assets")
	}
	if gzipTotal >= webui.MaxGzippedStaticBytes {
		t.Fatalf("gzipped static assets = %d bytes, exceeds budget < %d bytes", gzipTotal, webui.MaxGzippedStaticBytes)
	}
}

func TestWebUI_ManifestCacheHeaders(t *testing.T) {
	m, err := webui.NewAssetManifest()
	if err != nil {
		t.Fatalf("NewAssetManifest: %v", err)
	}
	if len(m.Hash()) != 10 {
		t.Fatalf("manifest hash len = %d, want 10", len(m.Hash()))
	}

	// Verify index.html has zero inline scripts or styles and no-store caching.
	idx := string(m.IndexHTML())
	if strings.Contains(idx, "{{ASSET_PREFIX}}") {
		t.Fatalf("unsubstituted ASSET_PREFIX in rendered index.html")
	}
	if strings.Contains(idx, "<style") {
		t.Fatalf("index.html must not contain inline <style> tags")
	}
	inlineScriptRe := regexp.MustCompile(`<script(?:\s[^>]*)?>\s*[^<\s]`)
	if inlineScriptRe.MatchString(idx) {
		t.Fatalf("index.html must not contain inline <script> bodies")
	}

	rec := httptest.NewRecorder()
	m.ServeIndex(rec, httptest.NewRequest(http.MethodGet, "/studio", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("ServeIndex status = %d, want 200", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("ServeIndex Cache-Control = %q, want no-store", cc)
	}

	// Verify immutable content-hashed asset with gzip compression.
	assetURL := m.Prefix() + "/app/app.mjs"
	req := httptest.NewRequest(http.MethodGet, assetURL, nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec = httptest.NewRecorder()
	m.ServeAsset(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("ServeAsset status = %d, want 200", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
		t.Fatalf("ServeAsset Cache-Control = %q, want immutable", cc)
	}
	if ce := rec.Header().Get("Content-Encoding"); ce != "gzip" {
		t.Fatalf("ServeAsset Content-Encoding = %q, want gzip", ce)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/javascript") {
		t.Fatalf("ServeAsset Content-Type = %q, want text/javascript", ct)
	}
	zr, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	plain, err := io.ReadAll(zr)
	_ = zr.Close()
	if err != nil || !strings.Contains(string(plain), "StudioApp") {
		t.Fatalf("decompressed app.mjs invalid: err=%v len=%d", err, len(plain))
	}

	// ETag 304 check.
	etag := rec.Header().Get("ETag")
	req304 := httptest.NewRequest(http.MethodGet, assetURL, nil)
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	m.ServeAsset(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("If-None-Match status = %d, want 304", rec304.Code)
	}

	// Wrong hash prefix returns 404.
	recBad := httptest.NewRecorder()
	m.ServeAsset(recBad, httptest.NewRequest(http.MethodGet, "/studio/assets/deadbeef00/app/app.mjs", nil))
	if recBad.Code != http.StatusNotFound {
		t.Fatalf("wrong hash status = %d, want 404", recBad.Code)
	}
}

func TestWebUI_VendorChecksums(t *testing.T) {
	vendorMD, err := os.ReadFile(filepath.Join("static", "vendor", "VENDOR.md"))
	if err != nil {
		t.Fatalf("read VENDOR.md: %v", err)
	}
	re := regexp.MustCompile("(?m)^\\|\\s*`([^`]+\\.mjs)`\\s*\\|[^|]+\\|[^|]+\\|\\s*`([0-9a-f]{64})`\\s*\\|")
	matches := re.FindAllStringSubmatch(string(vendorMD), -1)
	if len(matches) < 4 {
		t.Fatalf("expected at least 4 vendored ESM entries in VENDOR.md, got %d", len(matches))
	}
	for _, m := range matches {
		name, wantHex := m[1], m[2]
		raw, err := os.ReadFile(filepath.Join("static", "vendor", name))
		if err != nil {
			t.Fatalf("read vendor/%s: %v", name, err)
		}
		sum := sha256.Sum256(raw)
		gotHex := hex.EncodeToString(sum[:])
		if gotHex != wantHex {
			t.Errorf("vendor/%s sha256 = %s, want %s", name, gotHex, wantHex)
		}
	}
}

func TestWebUI_NoUnsafeDOMSinksOrExternalCDNs(t *testing.T) {
	err := filepath.Walk(filepath.Join("static", "app"), func(p string, info os.FileInfo, walkErr error) error {
		if walkErr != nil || info.IsDir() {
			return walkErr
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		src := string(raw)
		for _, forbidden := range []string{"dangerouslySetInnerHTML", ".innerHTML", "outerHTML", "document.write", "https://unpkg.com", "https://cdn.", "fonts.googleapis.com"} {
			if strings.Contains(src, forbidden) {
				t.Errorf("%s contains forbidden token %q", p, forbidden)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk static/app: %v", err)
	}
}
