package graph_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/graph"
)

// T-04-01-10
// FR-005 AC3
func FuzzGraphErrorDecode(f *testing.F) {
	dir := filepath.Join("..", "..", "..", "testdata", "fixtures", "threads", "errors")
	if entries, err := os.ReadDir(dir); err == nil {
		for _, ent := range entries {
			if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(dir, ent.Name()))
			if err != nil {
				continue
			}
			f.Add(400, raw)
			f.Add(503, raw)
		}
	}
	f.Add(500, []byte(`{"error":{"message":"boom","code":1}}`))
	f.Add(400, []byte(`not json at all`))
	f.Add(503, []byte(``))

	validCodes := make(map[errs.Code]bool)
	for _, info := range errs.Codes() {
		validCodes[info.Code] = true
	}

	f.Fuzz(func(t *testing.T, status int, body []byte) {
		if len(body) > 64<<10 {
			body = body[:64<<10]
		}
		if status < 100 {
			status = 100 + ((-status) % 500)
		} else if status > 599 {
			status = 100 + (status % 500)
		}

		got := graph.Classify(status, body)
		if got == nil {
			t.Fatalf("Classify(%d, %d bytes) returned nil", status, len(body))
		}
		if !validCodes[got.Code] {
			t.Fatalf("Classify(%d, ...) returned unknown code %q", status, got.Code)
		}
		if got.Upstream == nil {
			t.Fatalf("Classify(%d, ...) returned nil Upstream", status)
		}
		if !strings.HasPrefix(got.Upstream.Message, "[untrusted] ") {
			t.Fatalf("Upstream.Message %q missing [untrusted] prefix", got.Upstream.Message)
		}
		payload := strings.TrimPrefix(got.Upstream.Message, "[untrusted] ")
		payload = strings.TrimSuffix(payload, "…")
		if n := utf8.RuneCountInString(payload); n > 300 {
			t.Fatalf("Upstream.Message payload rune count = %d, want <= 300", n)
		}
	})
}
