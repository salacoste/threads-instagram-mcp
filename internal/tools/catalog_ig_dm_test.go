package tools_test

import (
	"slices"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/config"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

// T-20-02-2
// FR-123 AC1
func TestCatalog_IGDMRegisteredOnlyWithFlag(t *testing.T) {
	// Default Catalog() and Registry() must NOT contain any ig_dm_* tool.
	for _, e := range tools.Catalog() {
		if e.Toolset == "ig.dm" {
			t.Errorf("default Catalog() unexpectedly includes %q", e.Name)
		}
	}
	for _, e := range tools.Registry() {
		if e.Toolset == "ig.dm" {
			t.Errorf("default Registry() unexpectedly includes %q", e.Name)
		}
	}

	// IGDMCatalog() returns the 4 DM tools with exact toolset, classes, and annotations.
	dm := tools.IGDMCatalog()
	if len(dm) != 4 {
		t.Fatalf("len(IGDMCatalog()) = %d, want 4", len(dm))
	}
	wantClasses := map[string]tools.Class{
		"ig_dm_get_thread":   tools.ClassRead,
		"ig_dm_list_threads": tools.ClassRead,
		"ig_dm_send":         tools.ClassWrite,
		"ig_private_reply":   tools.ClassWrite,
	}
	for _, e := range dm {
		if e.Toolset != "ig.dm" {
			t.Errorf("%s: Toolset = %q, want ig.dm", e.Name, e.Toolset)
		}
		wantClass, ok := wantClasses[e.Name]
		if !ok {
			t.Errorf("unexpected DM tool %q", e.Name)
			continue
		}
		if e.Class != wantClass {
			t.Errorf("%s: Class = %q, want %q", e.Name, e.Class, wantClass)
		}
		if e.InputSchema == nil || e.OutputSchema == nil {
			t.Errorf("%s: missing input or output schema", e.Name)
		}
	}

	allWithDM := append(tools.Catalog(), dm...)

	// Without flag, even explicit --toolsets=ig.dm or ig.* yields zero DM tools.
	for _, ts := range [][]string{nil, {"ig.dm"}, {"ig.read", "ig.write", "ig.dm"}, {"ig.*"}} {
		got, err := tools.Enabled(allWithDM, config.Config{Toolsets: ts})
		if err != nil {
			t.Fatalf("Enabled(%v, flag=false): %v", ts, err)
		}
		for _, e := range got {
			if e.Toolset == "ig.dm" {
				t.Errorf("Enabled(%v, flag=false) leaked %q", ts, e.Name)
			}
		}
	}

	// With flag ON, ig.dm is automatically enabled and exposes all 3 tools.
	gotOn, err := tools.Enabled(allWithDM, config.Config{IGDM: config.IGDM{Enabled: true}})
	if err != nil {
		t.Fatalf("Enabled(flag=true): %v", err)
	}
	var gotDM []string
	for _, e := range gotOn {
		if e.Toolset == "ig.dm" {
			gotDM = append(gotDM, e.Name)
		}
	}
	wantDM := []string{"ig_dm_get_thread", "ig_dm_list_threads", "ig_dm_send", "ig_private_reply"}
	if !slices.Equal(gotDM, wantDM) {
		t.Errorf("Enabled(flag=true) DM tools = %v, want %v", gotDM, wantDM)
	}

	// With flag ON + readonly, only the 2 read DM tools remain.
	gotRO, err := tools.Enabled(allWithDM, config.Config{
		ReadOnly: true,
		IGDM:     config.IGDM{Enabled: true},
	})
	if err != nil {
		t.Fatalf("Enabled(flag=true, readonly=true): %v", err)
	}
	var gotDMRO []string
	for _, e := range gotRO {
		if e.Toolset == "ig.dm" {
			gotDMRO = append(gotDMRO, e.Name)
		}
	}
	wantDMRO := []string{"ig_dm_get_thread", "ig_dm_list_threads"}
	if !slices.Equal(gotDMRO, wantDMRO) {
		t.Errorf("Enabled(flag=true, readonly=true) DM tools = %v, want %v", gotDMRO, wantDMRO)
	}
}
