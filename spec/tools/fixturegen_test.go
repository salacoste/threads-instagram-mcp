package tools_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/tools/fixturegen"
)

func readFile(t *testing.T, rel string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", rel))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return b
}

// topLevelOrBody reads a string key from the top level of a redacted output, or from its "body" object.
func topLevelOrBody(t *testing.T, out []byte, key string) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("redacted output is not a JSON object: %v\n%s", err, out)
	}
	if s, ok := m[key].(string); ok {
		return s
	}
	if body, ok := m["body"].(map[string]any); ok {
		if s, ok := body[key].(string); ok {
			return s
		}
	}
	t.Fatalf("key %q not found at top level or under body in %s", key, out)
	return ""
}

// unescaped re-encodes a JSON document without HTML escaping, so "<redacted:...>" placeholders
// can be searched as text whether or not the implementation escaped them as \u003c.
func unescaped(t *testing.T, doc []byte) string {
	t.Helper()
	var v any
	if err := json.Unmarshal(doc, &v); err != nil {
		t.Fatalf("redacted output is not JSON: %v\n%s", err, doc)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		t.Fatalf("re-encode: %v", err)
	}
	return buf.String()
}

// T-02-01-4
// FR-008 AC4
func TestFixtureReport_SynthesizedShare(t *testing.T) {
	var buf bytes.Buffer
	if err := fixturegen.Report(filepath.Join("testdata", "report3"), &buf); err != nil {
		t.Fatalf("Report returned an error: %v", err)
	}
	want := "fixtures: 3, recorded: 1, docs: 1, synthesized: 1 (33.3%)"
	if got := strings.TrimSuffix(buf.String(), "\n"); got != want {
		t.Errorf("report line = %q, want %q", got, want)
	}
}

// T-02-01-5
// FR-008 AC4
func TestFixtureReport_MissingOriginFails(t *testing.T) {
	var buf bytes.Buffer
	err := fixturegen.Report(filepath.Join("testdata", "report-bad"), &buf)
	if err == nil {
		t.Fatalf("Report succeeded on a fixture with no _origin; output %q", buf.String())
	}
	if !strings.Contains(err.Error(), "no_origin.json") {
		t.Errorf("error %q does not name the file no_origin.json", err)
	}
}

// T-02-05-5
// FR-008 AC4
func TestFixturegen_RedactsTokensAndIDs(t *testing.T) {
	raw := readFile(t, "recorded/me_raw.json")
	out, err := fixturegen.Redact(raw, fixturegen.NewPlaceholders())
	if err != nil {
		t.Fatalf("Redact returned an error: %v", err)
	}
	s := unescaped(t, out)
	for _, original := range []string{"THAAxxxxxxxxxxxxxxxxxxxxxxxx", "1789", "marker_handle_zz"} {
		if strings.Contains(s, original) {
			t.Errorf("redacted output still contains %q:\n%s", original, s)
		}
	}
	if !strings.Contains(s, "<redacted:token:1>") {
		t.Errorf("output has no <redacted:token:1>:\n%s", s)
	}
	if n := strings.Count(s, "<redacted:id:1>"); n != 2 {
		t.Errorf("<redacted:id:1> occurs %d times, want 2 (the id value and the permalink):\n%s", n, s)
	}
	if got := topLevelOrBody(t, out, "_origin"); got != "recorded" {
		t.Errorf("_origin = %q, want recorded", got)
	}
	if got := topLevelOrBody(t, out, "_source"); !regexp.MustCompile(`^recorded:\d{4}-\d{2}-\d{2}$`).MatchString(got) {
		t.Errorf("_source = %q, want recorded:YYYY-MM-DD", got)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("output is not JSON: %v", err)
	}
	if v, _ := m["_redacted"].(bool); !v {
		t.Errorf("_redacted = %v, want true", m["_redacted"])
	}
}

// T-02-05-6
// FR-008 AC4
func TestFixturegen_PlaceholdersStableAcrossFiles(t *testing.T) {
	p := fixturegen.NewPlaceholders()
	redact := func(rel string) []byte {
		t.Helper()
		out, err := fixturegen.Redact(readFile(t, rel), p)
		if err != nil {
			t.Fatalf("Redact(%s): %v", rel, err)
		}
		return out
	}
	a := topLevelOrBody(t, redact("recorded/shared_a.json"), "id")
	b := topLevelOrBody(t, redact("recorded/shared_b.json"), "id")
	other := topLevelOrBody(t, redact("recorded/other_id.json"), "id")
	for name, v := range map[string]string{"shared_a": a, "shared_b": b, "other_id": other} {
		if !strings.HasPrefix(v, "<redacted:") {
			t.Errorf("%s: id = %q, want a <redacted:...> placeholder", name, v)
		}
	}
	if a != b {
		t.Errorf("the same id 1789 got different placeholders: %q and %q", a, b)
	}
	if other == a {
		t.Errorf("a different id 2468 got the same placeholder %q as 1789", other)
	}
}
