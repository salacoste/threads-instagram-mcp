package mcp_test

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

// nonEmpty in a golden file stands for any non-empty string (a human-readable message or
// hint whose exact wording the story does not fix).
const nonEmpty = "<non-empty>"

// substituteSentinels walks want and got together. Wherever want holds the nonEmpty
// sentinel, got must hold a non-empty string, which is then replaced by the sentinel so the
// two trees can be compared with reflect.DeepEqual.
func substituteSentinels(t *testing.T, path string, got, want any) any {
	t.Helper()
	switch w := want.(type) {
	case string:
		if w == nonEmpty {
			s, ok := got.(string)
			if !ok || s == "" {
				t.Errorf("%s = %#v, want a non-empty string", path, got)
				return got
			}
			return nonEmpty
		}
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return got
		}
		out := make(map[string]any, len(g))
		for k, v := range g {
			if wv, has := w[k]; has {
				out[k] = substituteSentinels(t, path+"."+k, v, wv)
			} else {
				out[k] = v
			}
		}
		return out
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			return got
		}
		out := make([]any, len(g))
		for i := range g {
			out[i] = substituteSentinels(t, path+"[]", g[i], w[i])
		}
		return out
	}
	return got
}

// T-01-10-10
// FR-003 AC1
// FR-003 AC2
func TestMCP_Both_ServerDiagnostics_Golden(t *testing.T) {
	cases := []struct {
		era    string
		golden string
	}{
		{eraModern, "testdata/server_diagnostics/local_modern.golden.json"},
		{eraLegacy, "testdata/server_diagnostics/local_legacy.golden.json"},
	}
	for _, tc := range cases {
		t.Run(tc.era, func(t *testing.T) {
			raw, err := os.ReadFile(tc.golden)
			if err != nil {
				t.Fatalf("reading golden: %v", err)
			}
			var want any
			if err := json.Unmarshal(raw, &want); err != nil {
				t.Fatalf("decoding golden: %v", err)
			}

			ts := newServer(t, withVersion("v0.0.0-test", "0000000"), withMode("local"))
			c := connect(t, ts, tc.era, tpStdio)

			res := c.call("server_diagnostics", map[string]any{})
			if res.IsError {
				t.Fatalf("server_diagnostics returned isError: %+v", res.StructuredContent)
			}
			got := normalize(t, res.StructuredContent)
			got = substituteSentinels(t, "$", got, want)
			if !reflect.DeepEqual(got, want) {
				gb, _ := json.MarshalIndent(got, "", "  ")
				wb, _ := json.MarshalIndent(want, "", "  ")
				t.Errorf("server_diagnostics differs from %s\n--- got ---\n%s\n--- want ---\n%s", tc.golden, gb, wb)
			}
		})
	}
}
