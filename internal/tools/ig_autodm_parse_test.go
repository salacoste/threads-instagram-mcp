package tools

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

func TestIGAutoDMCatalog_Metadata(t *testing.T) {
	cat := IGAutoDMCatalog()
	if len(cat) != 2 {
		t.Fatalf("len(IGAutoDMCatalog()) = %d, want 2", len(cat))
	}
	if cat[0].Name != "ig_autodm_rule_list" || cat[0].Toolset != ToolsetIGDM || cat[0].Class != ClassRead {
		t.Errorf("unexpected cat[0]: %+v", cat[0])
	}
	if !cat[0].Annotations.ReadOnlyHint || cat[0].Annotations.OpenWorldHint {
		t.Errorf("unexpected cat[0] annotations: %+v", cat[0].Annotations)
	}
	if cat[1].Name != "ig_autodm_rule_set" || cat[1].Toolset != ToolsetIGDM || cat[1].Class != ClassWrite {
		t.Errorf("unexpected cat[1]: %+v", cat[1])
	}
	if cat[1].Annotations.ReadOnlyHint || cat[1].Annotations.DestructiveHint {
		t.Errorf("unexpected cat[1] annotations: %+v", cat[1].Annotations)
	}
}

func TestParseIGAutoDMRuleSet_Valid(t *testing.T) {
	t.Run("match_any_defaults_enabled_true", func(t *testing.T) {
		raw := json.RawMessage(`{
			"media_id": "*",
			"match": "any",
			"dm_templates": ["Thanks for commenting!"]
		}`)
		got, err := ParseIGAutoDMRuleSet(raw)
		if err != nil {
			t.Fatalf("ParseIGAutoDMRuleSet: %v", err)
		}
		if got.MediaID != "*" || got.Match != "any" || !got.Enabled || len(got.DMTemplates) != 1 {
			t.Fatalf("unexpected parsed args: %+v", got)
		}
	})

	t.Run("full_rule_with_rotation_and_exclude", func(t *testing.T) {
		raw := json.RawMessage(`{
			"account": "@biz",
			"rule_id": "adm_1",
			"media_id": "17890001",
			"match": "word",
			"keywords": ["guide", "link"],
			"exclude": ["spam"],
			"dm_templates": ["T1", "T2", "T3"],
			"public_reply_templates": ["Sent DM!", "Check inbox!"],
			"enabled": false,
			"dry_run": true
		}`)
		got, err := ParseIGAutoDMRuleSet(raw)
		if err != nil {
			t.Fatalf("ParseIGAutoDMRuleSet: %v", err)
		}
		if got.Account != "@biz" || got.RuleID != "adm_1" || got.Enabled || !got.DryRun {
			t.Fatalf("unexpected parsed args: %+v", got)
		}
		if len(got.DMTemplates) != 3 || len(got.PublicReplyTemplates) != 2 || len(got.Exclude) != 1 {
			t.Fatalf("unexpected slices: %+v", got)
		}
	})

	t.Run("delete_rule", func(t *testing.T) {
		raw := json.RawMessage(`{"rule_id":"adm_123","delete":true}`)
		got, err := ParseIGAutoDMRuleSet(raw)
		if err != nil {
			t.Fatalf("ParseIGAutoDMRuleSet(delete): %v", err)
		}
		if !got.Delete || got.RuleID != "adm_123" {
			t.Fatalf("unexpected delete args: %+v", got)
		}
	})
}

func TestParseIGAutoDMRuleSet_Invalid(t *testing.T) {
	tooManyKeywords := make([]string, MaxIGAutoDMKeywords+1)
	for i := range tooManyKeywords {
		tooManyKeywords[i] = "kw"
	}
	tooManyKeywordsJSON, _ := json.Marshal(tooManyKeywords)

	// 251 4-byte emoji = 1004 UTF-8 bytes (> 1000 byte limit)
	overBytesDM := strings.Repeat("🔥", 251)
	overRunesReply := strings.Repeat("a", MaxIGAutoDMReplyRunes+1)

	cases := []struct {
		name string
		raw  string
	}{
		{
			name: "empty_body",
			raw:  ``,
		},
		{
			name: "unknown_field",
			raw:  `{"media_id":"*","match":"any","dm_templates":["hi"],"bogus":1}`,
		},
		{
			name: "delete_missing_rule_id",
			raw:  `{"delete":true}`,
		},
		{
			name: "missing_media_id",
			raw:  `{"match":"any","dm_templates":["hi"]}`,
		},
		{
			name: "invalid_match_mode",
			raw:  `{"media_id":"*","match":"regex","keywords":["hi"],"dm_templates":["hi"]}`,
		},
		{
			name: "word_missing_keywords",
			raw:  `{"media_id":"*","match":"word","dm_templates":["hi"]}`,
		},
		{
			name: "too_many_keywords",
			raw:  `{"media_id":"*","match":"contains","keywords":` + string(tooManyKeywordsJSON) + `,"dm_templates":["hi"]}`,
		},
		{
			name: "empty_dm_templates",
			raw:  `{"media_id":"*","match":"any","dm_templates":[]}`,
		},
		{
			name: "too_many_dm_templates",
			raw:  `{"media_id":"*","match":"any","dm_templates":["1","2","3","4","5","6"]}`,
		},
		{
			name: "dm_template_exceeds_1000_utf8_bytes",
			raw:  `{"media_id":"*","match":"any","dm_templates":["` + overBytesDM + `"]}`,
		},
		{
			name: "too_many_public_reply_templates",
			raw:  `{"media_id":"*","match":"any","dm_templates":["hi"],"public_reply_templates":["1","2","3","4","5","6"]}`,
		},
		{
			name: "public_reply_exceeds_2200_runes",
			raw:  `{"media_id":"*","match":"any","dm_templates":["hi"],"public_reply_templates":["` + overRunesReply + `"]}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseIGAutoDMRuleSet(json.RawMessage(tc.raw))
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if e, ok := errs.As(err); !ok || e.Code != errs.CodeInvalidArgument {
				t.Fatalf("expected CodeInvalidArgument, got %v", err)
			}
		})
	}
}

func TestParseIGAutoDMRuleList(t *testing.T) {
	got, err := ParseIGAutoDMRuleList(json.RawMessage(`{"account":" @creator "}`))
	if err != nil {
		t.Fatalf("ParseIGAutoDMRuleList: %v", err)
	}
	if got.Account != "@creator" {
		t.Fatalf("Account = %q, want @creator", got.Account)
	}

	if _, err := ParseIGAutoDMRuleList(json.RawMessage(`{"unknown":true}`)); err == nil {
		t.Fatal("expected error for unknown field")
	}
}
