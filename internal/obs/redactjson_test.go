package obs_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-03-02-4
// FR-011 AC1
func TestRedactJSON_KeysAndValues(t *testing.T) {
	markers := testkit.MarkerSecrets()
	reg := obs.NewSecretRegistry()
	for _, m := range markers.All() {
		reg.Register(m)
	}

	t.Run("nested_object_array_free_text", func(t *testing.T) {
		input := map[string]any{
			"token":         "raw-tok",
			"Authorization": "Bearer auth-val",
			"safe_id":       "op_0001",
			"attempts":      3,
			"ok":            true,
			"meta": map[string]any{
				"access_token":  markers.MetaToken,
				"client_secret": markers.AppSecret,
				"account_id":    "acc_1",
				"nested_url":    "https://graph.threads.net/me?fields=id&access_token=unreg_tok_123&code=unreg_code_456",
			},
			"items": []any{
				map[string]any{
					"refresh_token": "rt-val",
					"note":          "free text containing " + markers.MetaTokenB + " and " + markers.ApprovalCode,
				},
				"plain string with " + markers.MCPToken,
				"https://graph.threads.net/oauth?client_secret=unreg_cs_789&client_id=cid_1",
			},
		}
		raw, err := json.Marshal(input)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}

		out := obs.RedactJSONWith(raw, reg)
		testkit.ScanForMarkers(t, "RedactJSONWith", out)

		outStr := string(out)
		for _, forbidden := range []string{"raw-tok", "Bearer auth-val", "rt-val", "unreg_tok_123", "unreg_code_456", "unreg_cs_789"} {
			if strings.Contains(outStr, forbidden) {
				t.Errorf("RedactJSONWith leaked %q in %s", forbidden, outStr)
			}
		}

		var got map[string]any
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatalf("redacted output is not valid JSON: %v\n%s", err, outStr)
		}
		if got["token"] != obs.RedactedValue {
			t.Errorf("token = %v, want %q", got["token"], obs.RedactedValue)
		}
		if got["Authorization"] != obs.RedactedValue {
			t.Errorf("Authorization = %v, want %q", got["Authorization"], obs.RedactedValue)
		}
		if got["safe_id"] != "op_0001" {
			t.Errorf("safe_id = %v, want op_0001", got["safe_id"])
		}
		if got["attempts"] != float64(3) {
			t.Errorf("attempts = %v, want 3", got["attempts"])
		}
		if got["ok"] != true {
			t.Errorf("ok = %v, want true", got["ok"])
		}

		meta := got["meta"].(map[string]any)
		if meta["access_token"] != obs.RedactedValue || meta["client_secret"] != obs.RedactedValue {
			t.Errorf("meta denied keys not redacted: %v", meta)
		}
		if meta["account_id"] != "acc_1" {
			t.Errorf("meta.account_id = %v, want acc_1", meta["account_id"])
		}
		if gotURL, _ := meta["nested_url"].(string); !strings.Contains(gotURL, "fields=id") || !strings.Contains(gotURL, "access_token=[REDACTED]") || !strings.Contains(gotURL, "code=[REDACTED]") {
			t.Errorf("meta.nested_url = %q, want scrubbed query params with fields=id preserved", gotURL)
		}
	})

	t.Run("default_registry_single_arg", func(t *testing.T) {
		obs.DefaultRegistry().Register(markers.HMACKey)
		raw := []byte(`{"secret":"s1","msg":"leaked ` + markers.HMACKey + `","keep":"yes"}`)
		out := obs.RedactJSON(raw)
		testkit.ScanForMarkers(t, "RedactJSON", out)

		var got map[string]any
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}
		if got["secret"] != obs.RedactedValue {
			t.Errorf("secret = %v, want %q", got["secret"], obs.RedactedValue)
		}
		if got["msg"] != "leaked "+obs.RedactedValue {
			t.Errorf("msg = %v, want %q", got["msg"], "leaked "+obs.RedactedValue)
		}
		if got["keep"] != "yes" {
			t.Errorf("keep = %v, want yes", got["keep"])
		}
	})
}
