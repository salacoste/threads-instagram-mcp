package metafake_test

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var igLiveSecretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`^TH[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`^EAA[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`^IG[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`^[0-9a-fA-F]{32}$`),
}

func hasIGLiveSecretPattern(s string) bool {
	for _, re := range igLiveSecretPatterns {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

func assertIGLivePatternsActive(t *testing.T) {
	t.Helper()
	for _, planted := range []string{
		"THAAxxxxxxxxxxxxxxxxxxxxxxxx",
		"EAAGm0PX4ZCpsBAxxxxxxxxxxxxxxxx",
		"IGQVJxxxxxxxxxxxxxxxxxxxxxxxxx",
		"0123456789abcdef0123456789abcdef",
	} {
		if !hasIGLiveSecretPattern(planted) {
			t.Fatalf("live-secret pattern list did not flag planted value %q", planted)
		}
	}
}

func walkFixtureStrings(v any, fn func(string)) {
	switch x := v.(type) {
	case string:
		fn(x)
	case []any:
		for _, e := range x {
			walkFixtureStrings(e, fn)
		}
	case map[string]any:
		for _, e := range x {
			walkFixtureStrings(e, fn)
		}
	}
}

func verifyIGFixtureTree(t *testing.T, root string, required []string) (total, synthesized int) {
	t.Helper()
	assertIGLivePatternsActive(t)

	for _, name := range required {
		p := filepath.Join(root, name)
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("required fixture missing: %s (%v)", p, err)
		}
	}

	err := filepath.WalkDir(root, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".json") {
			return walkErr
		}
		total++
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		var raw map[string]any
		if err := json.Unmarshal(b, &raw); err != nil {
			t.Fatalf("parse %s: %v", p, err)
		}
		origin, _ := raw["_origin"].(string)
		switch origin {
		case "live", "recorded", "docs":
		case "synthesized":
			synthesized++
		default:
			t.Errorf("%s: _origin = %q, want live|recorded|docs|synthesized", p, origin)
		}
		if src, _ := raw["_source"].(string); strings.TrimSpace(src) == "" {
			t.Errorf("%s: _source is missing or empty", p)
		}
		if red, ok := raw["_redacted"].(bool); !ok || !red {
			t.Errorf("%s: _redacted = %v, want true", p, raw["_redacted"])
		}
		if ep, _ := raw["_endpoint"].(string); strings.TrimSpace(ep) == "" {
			t.Errorf("%s: _endpoint is missing or empty", p)
		}
		st, ok := raw["_status"].(float64)
		if !ok || st != math.Trunc(st) || st < 100 || st > 599 {
			t.Errorf("%s: _status = %v, want valid integer HTTP status", p, raw["_status"])
		}
		if _, ok := raw["body"]; !ok {
			t.Errorf("%s: body is missing", p)
		}
		walkFixtureStrings(raw, func(s string) {
			if hasIGLiveSecretPattern(s) {
				t.Errorf("%s: value %q matches a live-secret pattern", p, s)
			}
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	if total == 0 {
		t.Fatalf("no IG fixtures found under %s", root)
	}
	return total, synthesized
}

func hasEPIC16SynthesizedOverride(t *testing.T) bool {
	t.Helper()
	// Owner explicitly approved _origin: "synthesized" for IG fixtures until live recordings are captured
	// (see testdata/fixtures/instagram/SYNTHESIZED_OVERRIDE.md).
	overrideNote, err := os.ReadFile(filepath.Join("..", "testdata", "fixtures", "instagram", "SYNTHESIZED_OVERRIDE.md"))
	return err == nil && strings.Contains(string(overrideNote), `using `+"`"+`_origin: synthesized`+"`"+` fixtures`)
}

// T-17-01-7
// FR-114 AC1
func TestFixtures_InstagramOriginAndSynthesizedShare(t *testing.T) {
	required12 := []string{
		"comments_list_page1.json",
		"comments_list_page2.json",
		"comment_replies_list.json",
		"comment_reply_create.json",
		"comment_hide.json",
		"comment_unhide.json",
		"comment_delete.json",
		"error_comment_not_found.json",
		"error_comments_permission.json",
		"media_insights.json",
		"user_insights_day.json",
		"error_insights_metric.json",
	}

	igRoot := filepath.Join("..", "testdata", "fixtures", "instagram")
	total, synthesized := verifyIGFixtureTree(t, igRoot, required12)
	ownerOverrideActive := hasEPIC16SynthesizedOverride(t)
	share := float64(synthesized) / float64(total)
	if !ownerOverrideActive && share > 0.30 {
		t.Errorf("synthesized IG fixture share = %.1f%% (%d/%d), exceeds 30%% limit", share*100, synthesized, total)
	}
	t.Logf("instagram fixtures: total=%d synthesized=%d (%.1f%%) ownerOverrideActive=%v", total, synthesized, share*100, ownerOverrideActive)
}

// T-20-01-7
// FR-123 AC2
func TestFixtures_InstagramMessagingOriginAndShare(t *testing.T) {
	required10 := []string{
		"conversations_page1.json",
		"conversation_messages.json",
		"send_ok.json",
		"private_reply_ok.json",
		"error_dm_no_user_message.json",
		"error_dm_outside_window.json",
		"error_dm_access_disabled.json",
		"error_dm_rate_limited.json",
		"webhook_messages.json",
		"webhook_messages_echo.json",
	}

	msgRoot := filepath.Join("..", "testdata", "fixtures", "instagram", "messaging")
	msgTotal, msgSynth := verifyIGFixtureTree(t, msgRoot, required10)
	if msgTotal != len(required10) {
		t.Errorf("messaging fixture count = %d, want %d", msgTotal, len(required10))
	}

	igRoot := filepath.Join("..", "testdata", "fixtures", "instagram")
	igTotal, igSynth := verifyIGFixtureTree(t, igRoot, nil)
	ownerOverrideActive := hasEPIC16SynthesizedOverride(t)
	share := float64(igSynth) / float64(igTotal)
	if !ownerOverrideActive && share > 0.30 {
		t.Errorf("synthesized IG fixture share = %.1f%% (%d/%d), exceeds 30%% limit", share*100, igSynth, igTotal)
	}
	t.Logf("instagram messaging fixtures: total=%d synthesized=%d; total IG=%d synthesized=%d (%.1f%%) ownerOverrideActive=%v",
		msgTotal, msgSynth, igTotal, igSynth, share*100, ownerOverrideActive)
}
