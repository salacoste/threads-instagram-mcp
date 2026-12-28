package mcp_test

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"sort"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

// T-01-07-5
// FR-005 AC3
func TestErrorCodes_Golden(t *testing.T) {
	raw, err := os.ReadFile("testdata/errors.golden.json")
	if err != nil {
		t.Fatalf("reading golden: %v", err)
	}

	var want []errs.CodeInfo
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&want); err != nil {
		t.Fatalf("decoding golden: %v", err)
	}
	if len(want) == 0 {
		t.Fatal("golden is empty")
	}
	if !sort.SliceIsSorted(want, func(i, j int) bool { return want[i].Code < want[j].Code }) {
		t.Fatal("golden is not sorted by code")
	}

	got := errs.Codes()
	if !reflect.DeepEqual(got, want) {
		gotJSON, _ := json.MarshalIndent(got, "", "  ")
		wantJSON, _ := json.MarshalIndent(want, "", "  ")
		t.Fatalf("errs.Codes() differs from testdata/errors.golden.json\n got: %s\nwant: %s", gotJSON, wantJSON)
	}
}
