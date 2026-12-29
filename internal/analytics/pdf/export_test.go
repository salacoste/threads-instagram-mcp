package pdf

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWriteConfinedPDF_ConfinementAndRejection(t *testing.T) {
	exportRoot := t.TempDir()
	outsideDir := t.TempDir()

	// Valid nested relative path succeeds with 0600 permissions.
	written, err := WriteConfinedPDF(exportRoot, "2026/creator-kit.pdf", []byte("%PDF-1.4\n%%EOF\n"))
	if err != nil {
		t.Fatalf("WriteConfinedPDF valid: %v", err)
	}
	fi, err := os.Stat(written)
	if err != nil {
		t.Fatalf("stat written pdf: %v", err)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		t.Fatalf("expected 0600 permissions, got %o", fi.Mode().Perm())
	}

	// Reject traversal, absolute path, non-.pdf extension, and symlink escape.
	badPaths := []string{
		"../escape.pdf",
		"sub/../../escape.pdf",
		filepath.Join(outsideDir, "abs.pdf"),
		"kit.txt",
		"",
	}
	for _, bp := range badPaths {
		if _, err := WriteConfinedPDF(exportRoot, bp, []byte("%PDF-1.4")); err == nil {
			t.Errorf("expected error for bad path %q", bp)
		}
	}

	// Symlink inside exportRoot pointing outside must be rejected by os.OpenRoot.
	linkDir := filepath.Join(exportRoot, "escape_link")
	if err := os.Symlink(outsideDir, linkDir); err == nil {
		if _, err := WriteConfinedPDF(exportRoot, "escape_link/evil.pdf", []byte("%PDF-1.4")); err == nil {
			t.Fatal("expected symlink escape outside exportRoot to be rejected")
		}
	}
}

func TestPDFCache_PrincipalIsolationAndEviction(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	cache := NewPDFCache(2, 100, 15*time.Minute, func() time.Time { return now })

	id1, uri1 := cache.Put("principal-A", make([]byte, 40), RenderMeta{Pages: 2, Bytes: 40})
	if uri1 == "" {
		t.Fatal("expected non-empty URI")
	}

	// Principal A sees its own entry; Principal B gets a miss.
	if _, ok := cache.Get("principal-A", id1); !ok {
		t.Fatal("principal-A should retrieve its cached PDF")
	}
	if _, ok := cache.Get("principal-B", id1); ok {
		t.Fatal("principal-B must NOT retrieve principal-A's cached PDF")
	}

	// Add 2nd and 3rd entries -> maxItems=2 evicts oldest (id1).
	id2, _ := cache.Put("principal-A", make([]byte, 40), RenderMeta{Pages: 2, Bytes: 40})
	id3, _ := cache.Put("principal-A", make([]byte, 40), RenderMeta{Pages: 2, Bytes: 40})
	if cache.Len() != 2 {
		t.Fatalf("Len = %d, want 2", cache.Len())
	}
	if _, ok := cache.Get("principal-A", id1); ok {
		t.Fatal("id1 should have been evicted by maxItems=2")
	}
	if _, ok := cache.Get("principal-A", id2); !ok {
		t.Fatal("id2 should still be cached")
	}
	if _, ok := cache.Get("principal-A", id3); !ok {
		t.Fatal("id3 should still be cached")
	}

	// Advance clock past TTL -> expires cleanly.
	now = now.Add(16 * time.Minute)
	if _, ok := cache.Get("principal-A", id3); ok {
		t.Fatal("id3 should have expired after 15m TTL")
	}
}
