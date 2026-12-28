package media

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

type fixtureIndexEntry struct {
	File        string  `json:"file"`
	Format      string  `json:"format"`
	ContentType string  `json:"content_type"`
	Codec       string  `json:"codec"`
	Width       int     `json:"width"`
	Height      int     `json:"height"`
	DurationSec float64 `json:"duration_s"`
	Corrupt     bool    `json:"corrupt"`
}

// T-06-01-4
// FR-051 AC1
func TestInspect_SampleFiles(t *testing.T) {
	testkit.NoNetwork(t)

	dir := filepath.Join("..", "..", "testdata", "fixtures", "media")
	rawIdx, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if err != nil {
		t.Fatalf("read index.json: %v", err)
	}
	var entries []fixtureIndexEntry
	if err := json.Unmarshal(rawIdx, &entries); err != nil {
		t.Fatalf("unmarshal index.json: %v", err)
	}
	if len(entries) == 0 {
		t.Fatalf("index.json is empty")
	}

	for _, e := range entries {
		t.Run(e.File, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(dir, e.File))
			if err != nil {
				t.Fatalf("read %s: %v", e.File, err)
			}
			meta, err := Inspect(bytes.NewReader(data), int64(len(data)))
			if e.Corrupt {
				de, ok := errs.As(err)
				if !ok || de.Code != errs.CodeMediaInvalid || de.Details["constraint"] != "format" {
					t.Fatalf("Inspect(%s) = (%+v, %v), want media_invalid{constraint=format}", e.File, meta, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Inspect(%s) = %v, want nil", e.File, err)
			}
			if meta.Format != e.Format {
				t.Errorf("format = %q, want %q", meta.Format, e.Format)
			}
			if meta.ContentType != e.ContentType {
				t.Errorf("content_type = %q, want %q", meta.ContentType, e.ContentType)
			}
			if meta.Codec != e.Codec {
				t.Errorf("codec = %q, want %q", meta.Codec, e.Codec)
			}
			if meta.Width != e.Width || meta.Height != e.Height {
				t.Errorf("dimensions = %dx%d, want %dx%d", meta.Width, meta.Height, e.Width, e.Height)
			}
			if math.Abs(meta.Duration.Seconds()-e.DurationSec) > 0.01 {
				t.Errorf("duration = %v, want %vs", meta.Duration, e.DurationSec)
			}
			if meta.Bytes != int64(len(data)) {
				t.Errorf("bytes = %d, want %d", meta.Bytes, len(data))
			}
		})
	}
}

// T-06-01-6
// FR-051 AC1
func FuzzInspect(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{0xFF, 0xD8, 0xFF})
	f.Add([]byte{0x00, 0x00, 0x00, 0x10, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'})

	dir := filepath.Join("..", "..", "testdata", "fixtures", "media")
	for _, name := range []string{
		"ok_640x480.jpg", "ok_1080x1350.png", "ok_h264_5s.mp4",
		"ok_hevc_5s.mov", "vp9_5s.mp4", "anim.gif", "png_named.jpg", "corrupt.bin",
	} {
		if b, err := os.ReadFile(filepath.Join(dir, name)); err == nil {
			f.Add(b)
		}
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		meta, err := Inspect(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			de, ok := errs.As(err)
			if !ok || de.Code != errs.CodeMediaInvalid || de.Details["constraint"] != "format" {
				t.Fatalf("unexpected error shape for len=%d: %v", len(data), err)
			}
			return
		}
		if meta.Format == "" || meta.ContentType == "" {
			t.Fatalf("Inspect returned empty format/content_type without error: %+v", meta)
		}
	})
}
