package spec_test

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"testing"
)

const fixturesDir = "../testdata/fixtures/threads"

// knownEndpoints is the logical endpoint key list of STORY-02-01 (a literal, on purpose).
var knownEndpoints = []string{
	"me", "threads_create", "threads_publish", "container_status", "threads_list", "thread_get",
	"replies", "conversation", "mentions", "manage_reply", "delete", "keyword_search",
	"insights_media", "insights_user", "publishing_limit", "oauth_authorize", "oauth_access_token",
	"exchange_long_lived", "refresh_access_token", "webhook_replies", "webhook_mentions",
	"webhook_publish", "webhook_delete",
	"repost", "pending_replies", "manage_pending_reply",
}

// livePatterns are the live-secret patterns of STORY-02-01 AC3.
var livePatterns = []*regexp.Regexp{
	regexp.MustCompile(`^TH[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`^EAA[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`^IG[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`^[0-9a-fA-F]{32}$`),
}

type fixtureFile struct {
	name string
	raw  map[string]any
}

func loadFixtures(t *testing.T) []fixtureFile {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(fixturesDir, "*.json"))
	if err != nil {
		t.Fatalf("glob %s: %v", fixturesDir, err)
	}
	sort.Strings(paths)
	var out []fixtureFile
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatalf("%s is not a JSON object: %v", filepath.Base(p), err)
		}
		out = append(out, fixtureFile{name: filepath.Base(p), raw: m})
	}
	return out
}

func inList(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// walkStrings calls fn for every string value (not key) in a decoded JSON tree.
func walkStrings(v any, fn func(string)) {
	switch x := v.(type) {
	case string:
		fn(x)
	case []any:
		for _, e := range x {
			walkStrings(e, fn)
		}
	case map[string]any:
		for _, e := range x {
			walkStrings(e, fn)
		}
	}
}

func looksLikeLiveSecret(s string) bool {
	for _, re := range livePatterns {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

// T-02-01-1
// FR-008 AC4
func TestFixtures_ProvenanceFieldsPresent(t *testing.T) {
	files := loadFixtures(t)
	if len(files) < 1 {
		t.Fatalf("no fixtures found under %s; the starter set must have at least one file", fixturesDir)
	}
	for _, f := range files {
		origin, _ := f.raw["_origin"].(string)
		if !inList([]string{"recorded", "docs", "synthesized"}, origin) {
			t.Errorf("%s: _origin = %q, want recorded|docs|synthesized", f.name, origin)
		}
		if src, _ := f.raw["_source"].(string); src == "" {
			t.Errorf("%s: _source is missing or empty", f.name)
		}
		if red, ok := f.raw["_redacted"].(bool); !ok || !red {
			t.Errorf("%s: _redacted = %v, want true", f.name, f.raw["_redacted"])
		}
		ep, _ := f.raw["_endpoint"].(string)
		if !inList(knownEndpoints, ep) {
			t.Errorf("%s: _endpoint = %q is not a known endpoint key", f.name, ep)
		}
		st, ok := f.raw["_status"].(float64)
		if !ok || st != math.Trunc(st) || st < 100 || st > 599 {
			t.Errorf("%s: _status = %v, want an integer HTTP status", f.name, f.raw["_status"])
		}
		if _, ok := f.raw["body"]; !ok {
			t.Errorf("%s: body is missing", f.name)
		}
	}
}

// T-02-01-2
// FR-008 AC4
func TestFixtures_StarterSetCoversEndpoints(t *testing.T) {
	files := loadFixtures(t)
	if len(files) < 1 {
		t.Fatalf("no fixtures found under %s", fixturesDir)
	}
	ok200 := map[string]bool{}
	byName := map[string]fixtureFile{}
	for _, f := range files {
		byName[f.name] = f
		ep, _ := f.raw["_endpoint"].(string)
		if st, _ := f.raw["_status"].(float64); st == 200 {
			ok200[ep] = true
		}
	}
	for _, key := range knownEndpoints {
		if !ok200[key] {
			t.Errorf("endpoint %q has no fixture with _status 200", key)
		}
	}
	for _, name := range []string{
		"error_rate_limit_4.json", "error_rate_limit_17.json", "error_rate_limit_32.json",
		"error_rate_limit_613.json", "error_token_expired.json", "error_container_not_ready.json",
		"error_container_download_failed.json", "error_invalid_param.json",
	} {
		if _, ok := byName[name]; !ok {
			t.Errorf("named error fixture %s is missing", name)
		}
	}
	// Meta error codes the named fixtures stand for (STORY-02-01 scope, STORY-02-04 AC4/AC5).
	wantCode := map[string]float64{
		"error_rate_limit_4.json": 4, "error_rate_limit_17.json": 17, "error_rate_limit_32.json": 32,
		"error_rate_limit_613.json": 613, "error_token_expired.json": 190,
	}
	for name, code := range wantCode {
		f, ok := byName[name]
		if !ok {
			continue
		}
		if got, _ := errorOf(f)["code"].(float64); got != code {
			t.Errorf("%s: error.code = %v, want %v", name, got, code)
		}
	}
	if f, ok := byName["error_token_expired.json"]; ok {
		if got, _ := errorOf(f)["error_subcode"].(float64); got != 463 {
			t.Errorf("error_token_expired.json: error.error_subcode = %v, want 463", got)
		}
	}
}

// errorOf returns the Graph error object of a fixture body, or nil.
func errorOf(f fixtureFile) map[string]any {
	body, _ := f.raw["body"].(map[string]any)
	e, _ := body["error"].(map[string]any)
	return e
}

// T-02-01-3
// FR-008 AC4
func TestFixtures_NoLiveSecretPatterns(t *testing.T) {
	// The matcher must flag planted live-looking values, or a clean scan proves nothing.
	for _, planted := range []string{
		"THAAxxxxxxxxxxxxxxxxxxxxxxxx", "EAAGm0PX4ZCpsBAxxxxxxxxxxxxxxxx",
		"IGQVJxxxxxxxxxxxxxxxxxxxxxxxxx", "0123456789abcdef0123456789abcdef",
	} {
		if !looksLikeLiveSecret(planted) {
			t.Fatalf("pattern list does not flag the planted value %q", planted)
		}
	}
	files := loadFixtures(t)
	if len(files) < 1 {
		t.Fatalf("no fixtures scanned under %s", fixturesDir)
	}
	for _, f := range files {
		walkStrings(f.raw, func(s string) {
			if looksLikeLiveSecret(s) {
				t.Errorf("%s: value %q matches a live-secret pattern", f.name, s)
			}
		})
	}
}
