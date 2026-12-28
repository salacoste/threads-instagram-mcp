package mcp_test

import (
	"encoding/json"
	"os"
	"reflect"
	"sort"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

// wireAnnotations and wireEntry are the golden file shape. They are test-local on purpose:
// the goldens are hand-written and must not depend on struct tags of the code under test.
type wireAnnotations struct {
	ReadOnlyHint    bool `json:"readOnlyHint"`
	DestructiveHint bool `json:"destructiveHint"`
	IdempotentHint  bool `json:"idempotentHint"`
	OpenWorldHint   bool `json:"openWorldHint"`
}

type wireEntry struct {
	Name         string          `json:"name"`
	Toolset      string          `json:"toolset"`
	Class        string          `json:"class"`
	Annotations  wireAnnotations `json:"annotations"`
	InputSchema  any             `json:"inputSchema,omitempty"`
	OutputSchema any             `json:"outputSchema,omitempty"`
}

func toWire(es []tools.Entry, withSchemas bool) []wireEntry {
	out := make([]wireEntry, 0, len(es))
	for _, e := range es {
		w := wireEntry{
			Name:    e.Name,
			Toolset: e.Toolset,
			Class:   string(e.Class),
			Annotations: wireAnnotations{
				ReadOnlyHint:    e.Annotations.ReadOnlyHint,
				DestructiveHint: e.Annotations.DestructiveHint,
				IdempotentHint:  e.Annotations.IdempotentHint,
				OpenWorldHint:   e.Annotations.OpenWorldHint,
			},
		}
		if withSchemas {
			w.InputSchema = e.InputSchema
			w.OutputSchema = e.OutputSchema
		}
		out = append(out, w)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// normalize round-trips v through JSON so that map[string]any, []any and numbers compare
// the same way on both sides.
func normalize(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return out
}

func readGolden(t *testing.T, path string) []wireEntry {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading golden %s: %v", path, err)
	}
	var want []wireEntry
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatalf("decoding golden %s: %v", path, err)
	}
	if len(want) == 0 {
		t.Fatalf("golden %s is empty", path)
	}
	return want
}

// T-01-10-1
// FR-004 AC1
func TestCatalog_Golden(t *testing.T) {
	want := readGolden(t, "testdata/catalog.golden.json")

	got := toWire(tools.Catalog(), true)
	if len(got) == 0 {
		t.Fatal("Catalog() is empty")
	}
	if !reflect.DeepEqual(normalize(t, got), normalize(t, want)) {
		gb, _ := json.MarshalIndent(normalize(t, got), "", "  ")
		wb, _ := json.MarshalIndent(normalize(t, want), "", "  ")
		t.Fatalf("catalog differs from testdata/catalog.golden.json\n--- got ---\n%s\n--- want ---\n%s", gb, wb)
	}
}

// T-01-10-2
// FR-004 AC1
func TestCatalog_RegistryGolden(t *testing.T) {
	want := readGolden(t, "testdata/registry.golden.json")

	reg := tools.Registry()
	if len(reg) == 0 {
		t.Fatal("Registry() is empty")
	}
	got := toWire(reg, false)
	if !reflect.DeepEqual(got, want) {
		gotNames := make([]string, len(got))
		for i, e := range got {
			gotNames[i] = e.Name
		}
		wantNames := make([]string, len(want))
		for i, e := range want {
			wantNames[i] = e.Name
		}
		if !reflect.DeepEqual(gotNames, wantNames) {
			t.Fatalf("registry tool names differ\n got: %v\nwant: %v", gotNames, wantNames)
		}
		for i := range got {
			if !reflect.DeepEqual(got[i], want[i]) {
				t.Fatalf("registry entry %q differs\n got: %+v\nwant: %+v", want[i].Name, got[i], want[i])
			}
		}
	}

	// Every catalog entry matches its registry entry (Wave 0: server_diagnostics only).
	byName := map[string]wireEntry{}
	for _, e := range got {
		byName[e.Name] = e
	}
	cat := toWire(tools.Catalog(), false)
	if len(cat) == 0 {
		t.Fatal("Catalog() is empty")
	}
	for _, c := range cat {
		r, ok := byName[c.Name]
		if !ok {
			t.Errorf("catalog tool %q is not in the registry", c.Name)
			continue
		}
		if !reflect.DeepEqual(c, r) {
			t.Errorf("catalog tool %q differs from its registry entry\n catalog: %+v\nregistry: %+v", c.Name, c, r)
		}
	}
}

// T-01-10-3
// FR-004 AC2
func TestCatalog_AnnotationsMatchClass(t *testing.T) {
	reg := tools.Registry()
	if len(reg) == 0 {
		t.Fatal("Registry() is empty")
	}
	for _, e := range reg {
		a := e.Annotations
		switch e.Class {
		case tools.ClassDestructive:
			if !a.DestructiveHint || a.ReadOnlyHint {
				t.Errorf("%s: class destructive needs destructiveHint=true, readOnlyHint=false; got %+v", e.Name, a)
			}
		case tools.ClassRead:
			if !a.ReadOnlyHint || a.DestructiveHint {
				t.Errorf("%s: class read needs readOnlyHint=true, destructiveHint=false; got %+v", e.Name, a)
			}
		case tools.ClassLocal, tools.ClassWrite:
			if a.ReadOnlyHint || a.DestructiveHint {
				t.Errorf("%s: class %s needs readOnlyHint=false and destructiveHint=false; got %+v", e.Name, e.Class, a)
			}
		default:
			t.Errorf("%s: unknown class %q", e.Name, e.Class)
		}
	}
}

// T-01-10-4
// FR-004 AC5
func TestCatalog_NoTopLevelCombinators(t *testing.T) {
	cat := tools.Catalog()
	if len(cat) == 0 {
		t.Fatal("Catalog() is empty")
	}
	for _, e := range cat {
		if e.InputSchema == nil {
			t.Errorf("%s: input schema is nil", e.Name)
			continue
		}
		if e.InputSchema["type"] != "object" {
			t.Errorf("%s: input schema type = %v, want \"object\"", e.Name, e.InputSchema["type"])
		}
		for _, k := range []string{"anyOf", "oneOf", "allOf"} {
			if _, bad := e.InputSchema[k]; bad {
				t.Errorf("%s: input schema has top-level %s", e.Name, k)
			}
		}
	}
}
