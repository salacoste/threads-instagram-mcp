// Package webui implements the opt-in embedded Web Studio SPA, mode-aware authentication,
// double-defense CSRF, principal-scoped SSE broker, and REST APIs (EPIC-32).
package webui

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"sort"
	"strings"
)

// MaxGzippedStaticBytes is the hard ceiling on total gzipped embedded static assets (200 KB).
const MaxGzippedStaticBytes = 200 * 1024

//go:embed all:static
var staticFS embed.FS

type embeddedAsset struct {
	contentType string
	raw         []byte
	gzipped     []byte
	etag        string
}

// AssetManifest holds the content-hashed embedded asset map and rendered SPA shell HTML.
type AssetManifest struct {
	hash      string
	prefix    string
	indexHTML []byte
	assets    map[string]embeddedAsset
}

// NewAssetManifest walks the embedded static filesystem, computes a deterministic
// content hash (/studio/assets/<sha256[:10]>/...), pre-compresses assets for gzip delivery,
// and prepares the SPA index.html shell with zero inline scripts or styles.
func NewAssetManifest() (*AssetManifest, error) {
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		return nil, fmt.Errorf("webui: open embedded static fs: %w", err)
	}

	var paths []string
	err = fs.WalkDir(sub, ".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		paths = append(paths, p)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("webui: walk embedded static fs: %w", err)
	}
	sort.Strings(paths)

	h := sha256.New()
	rawFiles := make(map[string][]byte, len(paths))
	for _, p := range paths {
		data, readErr := fs.ReadFile(sub, p)
		if readErr != nil {
			return nil, fmt.Errorf("webui: read embedded %s: %w", p, readErr)
		}
		rawFiles[p] = data
		_, _ = h.Write([]byte(p))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(data)
		_, _ = h.Write([]byte{0})
	}

	fullHex := hex.EncodeToString(h.Sum(nil))
	shortHash := fullHex[:10]
	prefix := "/studio/assets/" + shortHash

	indexTemplate, ok := rawFiles["index.html"]
	if !ok {
		return nil, fmt.Errorf("webui: embedded static/index.html is missing")
	}
	renderedIndex := bytes.ReplaceAll(indexTemplate, []byte("{{ASSET_PREFIX}}"), []byte(prefix))

	assets := make(map[string]embeddedAsset, len(rawFiles))
	for p, data := range rawFiles {
		if p == "index.html" || strings.HasSuffix(p, ".md") {
			continue
		}
		gz, gzErr := gzipBytes(data)
		if gzErr != nil {
			return nil, fmt.Errorf("webui: gzip %s: %w", p, gzErr)
		}
		fileSum := sha256.Sum256(data)
		assets[p] = embeddedAsset{
			contentType: contentTypeForPath(p),
			raw:         data,
			gzipped:     gz,
			etag:        `"` + hex.EncodeToString(fileSum[:8]) + `"`,
		}
	}

	return &AssetManifest{
		hash:      shortHash,
		prefix:    prefix,
		indexHTML: renderedIndex,
		assets:    assets,
	}, nil
}

// Hash returns the 10-character deterministic SHA-256 prefix for this embedded bundle.
func (m *AssetManifest) Hash() string {
	if m == nil {
		return ""
	}
	return m.hash
}

// Prefix returns "/studio/assets/<hash>".
func (m *AssetManifest) Prefix() string {
	if m == nil {
		return ""
	}
	return m.prefix
}

// IndexHTML returns a copy of the rendered SPA shell HTML.
func (m *AssetManifest) IndexHTML() []byte {
	if m == nil {
		return nil
	}
	return append([]byte(nil), m.indexHTML...)
}

// ServeIndex serves the SPA index.html with Cache-Control: no-store.
func (m *AssetManifest) ServeIndex(w http.ResponseWriter, r *http.Request) {
	if m == nil || w == nil {
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r == nil || r.Method != http.MethodHead {
		_, _ = w.Write(m.indexHTML)
	}
}

// ServeAsset serves an immutable content-hashed asset from /studio/assets/<hash>/<relpath>.
func (m *AssetManifest) ServeAsset(w http.ResponseWriter, r *http.Request) {
	if m == nil || w == nil || r == nil {
		http.NotFound(w, r)
		return
	}
	wantPrefix := m.prefix + "/"
	if !strings.HasPrefix(r.URL.Path, wantPrefix) {
		http.NotFound(w, r)
		return
	}
	rel := path.Clean(strings.TrimPrefix(r.URL.Path, wantPrefix))
	if rel == "." || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "..") {
		http.NotFound(w, r)
		return
	}
	asset, ok := m.assets[rel]
	if !ok {
		http.NotFound(w, r)
		return
	}

	hdr := w.Header()
	hdr.Set("Content-Type", asset.contentType)
	hdr.Set("Cache-Control", "public, max-age=31536000, immutable")
	hdr.Set("Vary", "Accept-Encoding")
	hdr.Set("ETag", asset.etag)

	if r.Header.Get("If-None-Match") == asset.etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	useGzip := strings.Contains(strings.ToLower(r.Header.Get("Accept-Encoding")), "gzip")
	if useGzip {
		hdr.Set("Content-Encoding", "gzip")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(asset.gzipped)
		}
		return
	}

	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(asset.raw)
	}
}

// TotalGzippedBytes computes the combined gzipped size of all embedded static assets.
func TotalGzippedBytes() (rawTotal int, gzipTotal int, err error) {
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		return 0, 0, err
	}
	err = fs.WalkDir(sub, ".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		data, readErr := fs.ReadFile(sub, p)
		if readErr != nil {
			return readErr
		}
		gz, gzErr := gzipBytes(data)
		if gzErr != nil {
			return gzErr
		}
		rawTotal += len(data)
		gzipTotal += len(gz)
		return nil
	})
	return rawTotal, gzipTotal, err
}

func gzipBytes(in []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := zw.Write(in); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func contentTypeForPath(p string) string {
	switch strings.ToLower(path.Ext(p)) {
	case ".mjs", ".js":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".html":
		return "text/html; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	default:
		return "application/octet-stream"
	}
}
