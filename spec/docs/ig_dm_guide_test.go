package docs_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// T-20-06-1
// FR-123 AC3
// NFR-COMP-4
func TestDocs_IGDMGuide_AnchorsAndReasonsBothLanguages(t *testing.T) {
	root := repoRoot(t)

	requiredAnchors := []string{
		"advanced-access",
		"allow-access-to-messages",
		"messaging-window",
		"human-agent",
		"bot-disclosure",
		"rate-limits",
		"troubleshooting",
	}
	requiredReasons := []string{
		"no_user_message",
		"outside_24h_window",
		"outside_human_agent_window",
		"human_agent_not_enabled",
		"ig_messages_access_disabled",
	}

	files := []string{
		"docs/guides/instagram-dms.md",
		"docs/guides/instagram-dms.ru.md",
	}

	for _, rel := range files {
		t.Run(rel, func(t *testing.T) {
			raw := readRepoFile(t, root, rel)

			// Verify owner policy review status header date is present at top.
			if !strings.Contains(raw, "2026-12-28") {
				t.Errorf("%s missing review status date header", rel)
			}

			anchors := collectAnchors(raw)
			for _, a := range requiredAnchors {
				if !anchors[a] {
					t.Errorf("%s missing required anchor #%s", rel, a)
				}
			}

			sections := parseH2Sections(raw)
			if len(sections) != len(requiredAnchors) {
				t.Errorf("%s has %d ## sections, want %d", rel, len(sections), len(requiredAnchors))
			}

			var troubleshootingBody string
			for _, sec := range sections {
				if strings.Contains(strings.ToLower(sec.heading), "troubleshooting") {
					troubleshootingBody = sec.body
					break
				}
			}
			if troubleshootingBody == "" {
				t.Fatalf("%s missing Troubleshooting ## section", rel)
			}
			for _, reason := range requiredReasons {
				if !strings.Contains(troubleshootingBody, reason) {
					t.Errorf("%s #troubleshooting missing reason code %q", rel, reason)
				}
			}
		})
	}

	// Verify EN/RU structural parity on the guide pair (matching TestDocs_ENRUParity rules).
	enRaw := readRepoFile(t, root, files[0])
	ruRaw := readRepoFile(t, root, files[1])
	enBlocks := parseFencedBlocks(enRaw)
	ruBlocks := parseFencedBlocks(ruRaw)
	if len(enBlocks) != len(ruBlocks) {
		t.Fatalf("EN vs RU fenced block count mismatch (%d vs %d)", len(enBlocks), len(ruBlocks))
	}
	for i := range enBlocks {
		if enBlocks[i].lang != ruBlocks[i].lang || enBlocks[i].content != ruBlocks[i].content {
			t.Errorf("EN vs RU fenced block #%d differs:\nEN (%s):\n%s\nRU (%s):\n%s",
				i+1, enBlocks[i].lang, enBlocks[i].content, ruBlocks[i].lang, ruBlocks[i].content)
		}
	}
}

// T-20-06-2
// FR-123 AC3
// NFR-COMP-4
func TestDocs_IGDMWarnings_DocLinksResolve(t *testing.T) {
	root := repoRoot(t)
	goldenPath := filepath.Join(root, "spec", "mcp", "testdata", "server_diagnostics", "ig_dm_on.golden.json")
	raw, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read %s: %v", goldenPath, err)
	}

	var diag struct {
		Warnings []struct {
			Code string `json:"code"`
			Doc  string `json:"doc"`
		} `json:"warnings"`
	}
	if err := json.Unmarshal(raw, &diag); err != nil {
		t.Fatalf("unmarshal ig_dm_on.golden.json: %v", err)
	}
	if len(diag.Warnings) == 0 {
		t.Fatalf("ig_dm_on.golden.json has no warnings")
	}

	dmWarnings := 0
	for _, w := range diag.Warnings {
		if !strings.HasPrefix(w.Code, "ig_dm_") {
			continue
		}
		dmWarnings++
		if w.Doc == "" {
			t.Errorf("warning %q has empty doc link", w.Code)
			continue
		}
		filePart, anchorPart, hasAnchor := strings.Cut(w.Doc, "#")
		if filePart == "" {
			t.Errorf("warning %q doc link %q missing file path", w.Code, w.Doc)
			continue
		}
		targetAbs := filepath.Join(root, filepath.FromSlash(filePart))
		if _, err := os.Stat(targetAbs); err != nil {
			t.Errorf("warning %q doc link %q does not exist: %v", w.Code, w.Doc, err)
			continue
		}
		if hasAnchor && anchorPart != "" {
			anchors := collectAnchors(readRepoFile(t, root, filePart))
			if !anchors[anchorPart] {
				t.Errorf("warning %q doc link %q: anchor #%s not found in %s", w.Code, w.Doc, anchorPart, filePart)
			}
		}
	}
	if dmWarnings < 2 {
		t.Errorf("expected at least 2 ig_dm_* warnings in ig_dm_on.golden.json, found %d", dmWarnings)
	}
}
