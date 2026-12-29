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

	// IGDMCatalog() returns the 5 DM tools with exact toolset, classes, and annotations.
	dm := tools.IGDMCatalog()
	if len(dm) != 5 {
		t.Fatalf("len(IGDMCatalog()) = %d, want 5", len(dm))
	}
	wantClasses := map[string]tools.Class{
		"ig_dm_get_thread":   tools.ClassRead,
		"ig_dm_list_threads": tools.ClassRead,
		"ig_dm_send":         tools.ClassWrite,
		"ig_dm_set_profile":  tools.ClassWrite,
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

	// IGAutoDMCatalog() returns the 2 opt-in AutoDM tools, and CRMCatalog() returns the 6
	// Wave-11 double-opt-in CRM flow/lead tools (13 ig.dm tools total).
	autoDM := tools.IGAutoDMCatalog()
	if len(autoDM) != 2 {
		t.Fatalf("len(IGAutoDMCatalog()) = %d, want 2", len(autoDM))
	}
	crmTools := tools.CRMCatalog()
	if len(crmTools) != 6 {
		t.Fatalf("len(CRMCatalog()) = %d, want 6", len(crmTools))
	}

	allWithDM := append(append(append(tools.Catalog(), dm...), autoDM...), crmTools...)

	// Without --enable-ig-dm, even explicit --toolsets=ig.dm, ig.*, or --enable-ig-autodm yields zero ig.dm tools.
	for _, cfg := range []config.Config{
		{Toolsets: nil},
		{Toolsets: []string{"ig.dm"}},
		{Toolsets: []string{"ig.read", "ig.write", "ig.dm"}},
		{Toolsets: []string{"ig.*"}},
		{IGDM: config.IGDM{AutoDMEnabled: true}},
	} {
		got, err := tools.Enabled(allWithDM, cfg)
		if err != nil {
			t.Fatalf("Enabled(%+v): %v", cfg, err)
		}
		for _, e := range got {
			if e.Toolset == "ig.dm" {
				t.Errorf("Enabled(%+v) leaked %q", cfg, e.Name)
			}
		}
	}

	// With --enable-ig-dm ONLY (without --enable-ig-autodm), exposes the 5 DM tools and hides AutoDM + CRM tools.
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
	wantDM := []string{"ig_dm_get_thread", "ig_dm_list_threads", "ig_dm_send", "ig_dm_set_profile", "ig_private_reply"}
	if !slices.Equal(gotDM, wantDM) {
		t.Errorf("Enabled(flag=true) DM tools = %v, want %v", gotDM, wantDM)
	}

	// With BOTH --enable-ig-dm AND --enable-ig-autodm (double opt-in), exposes all 13 ig.dm tools.
	gotAutoDM, err := tools.Enabled(allWithDM, config.Config{IGDM: config.IGDM{Enabled: true, AutoDMEnabled: true}})
	if err != nil {
		t.Fatalf("Enabled(dm+autodm): %v", err)
	}
	var gotAllDM []string
	for _, e := range gotAutoDM {
		if e.Toolset == "ig.dm" {
			gotAllDM = append(gotAllDM, e.Name)
		}
	}
	wantAllDM := []string{
		"ig_dm_get_thread", "ig_dm_list_threads", "ig_dm_send", "ig_dm_set_profile", "ig_private_reply",
		"ig_autodm_rule_list", "ig_autodm_rule_set",
		"crm_lead_delete", "crm_leads_list", "ig_dm_flow_delete", "ig_dm_flow_list", "ig_dm_flow_set", "ig_dm_flow_simulate",
	}
	if !slices.Equal(gotAllDM, wantAllDM) {
		t.Errorf("Enabled(dm+autodm) DM tools = %v, want %v", gotAllDM, wantAllDM)
	}

	// With BOTH flags ON + readonly, only the 6 read/local ig.dm tools remain.
	gotRO, err := tools.Enabled(allWithDM, config.Config{
		ReadOnly: true,
		IGDM:     config.IGDM{Enabled: true, AutoDMEnabled: true},
	})
	if err != nil {
		t.Fatalf("Enabled(dm+autodm, readonly=true): %v", err)
	}
	var gotDMRO []string
	for _, e := range gotRO {
		if e.Toolset == "ig.dm" {
			gotDMRO = append(gotDMRO, e.Name)
		}
	}
	wantDMRO := []string{
		"ig_dm_get_thread", "ig_dm_list_threads", "ig_autodm_rule_list",
		"crm_leads_list", "ig_dm_flow_list", "ig_dm_flow_simulate",
	}
	if !slices.Equal(gotDMRO, wantDMRO) {
		t.Errorf("Enabled(dm+autodm, readonly=true) DM tools = %v, want %v", gotDMRO, wantDMRO)
	}
}
