package tools

import (
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/config"
)

var defaultToolsets = []string{
	"threads.read",
	"threads.write",
	"media",
	"accounts",
	"ops",
}

var knownToolsets = map[string]bool{
	"threads.read":       true,
	"threads.write":      true,
	"threads.moderation": true,
	"threads.delete":     true,
	"ig.read":            true,
	"ig.write":           true,
	"ig.moderation":      true,
	"ig.delete":          true,
	"ig.insights":        true,
	"ig.dm":              true,
	"media":              true,
	"accounts":           true,
	"ops":                true,
	"insights":           true,
	"audit":              true,
	ToolsetDrafts:        true,
	ToolsetMediaPrep:     true,
	ToolsetIntel:         true,
	ToolsetIntelBYOK:     true,
}

const (
	toolsetsHint     = "use one or more of: accounts, audit, drafts, ig.*, insights, intel, intel.byok, media, media.prep, ops, threads.delete, threads.moderation, threads.read, threads.write"
	toolsProfileHint = "use one of: threads, instagram, read, creator, all"
)

// ResolveToolsProfile maps a high-level --tools profile name to its explicit toolset list
// (STORY-29-01). The ig.dm toolset is included ONLY for profiles that support Instagram DMs
// ("instagram", "all") AND only when igDMEnabled is true.
func ResolveToolsProfile(profile string, igDMEnabled bool) ([]string, error) {
	switch strings.TrimSpace(profile) {
	case "threads":
		return []string{
			"threads.read", "threads.write", "threads.moderation", "threads.delete",
			"media", "accounts", "ops",
		}, nil
	case "instagram":
		out := []string{
			"ig.read", "ig.write", "ig.moderation", "ig.delete", "ig.insights",
			"media", "accounts", "ops",
		}
		if igDMEnabled {
			out = append(out, "ig.dm")
		}
		return out, nil
	case "read":
		return []string{
			"threads.read", "ig.read", "insights", "ig.insights", "drafts",
			ToolsetIntel, "media", "accounts", "ops", "audit",
		}, nil
	case "creator":
		return []string{
			"threads.read", "threads.write", "ig.read", "ig.write",
			"drafts", "insights", "ig.insights", "media", ToolsetMediaPrep, ToolsetIntel, "accounts", "ops",
		}, nil
	case "all":
		out := []string{
			"threads.read", "threads.write", "threads.moderation", "threads.delete",
			"insights",
			"ig.read", "ig.write", "ig.moderation", "ig.delete", "ig.insights",
			"drafts", "media", ToolsetMediaPrep, ToolsetIntel, "accounts", "ops", "audit",
		}
		if igDMEnabled {
			out = append(out, "ig.dm")
		}
		return out, nil
	default:
		return nil, &config.KeyError{
			Key:   "tools",
			Value: profile,
			Hint:  toolsProfileHint,
		}
	}
}

// FilterDisabled removes any Entry whose tool name is listed in disabled (case-insensitive)
// and returns both the remaining entries and a normalized lookup map of blocked tool names
// (STORY-29-03).
func FilterDisabled(entries []Entry, disabled []string) (enabled []Entry, blocked map[string]bool) {
	blocked = make(map[string]bool, len(disabled))
	for _, raw := range disabled {
		if norm := strings.ToLower(strings.TrimSpace(raw)); norm != "" {
			blocked[norm] = true
		}
	}
	if len(blocked) == 0 {
		out := make([]Entry, len(entries))
		copy(out, entries)
		return out, blocked
	}
	enabled = make([]Entry, 0, len(entries))
	for _, e := range entries {
		if blocked[strings.ToLower(e.Name)] {
			continue
		}
		enabled = append(enabled, e)
	}
	return enabled, blocked
}

// Enabled filters reg by the tools profile / toolsets, read-only switch, and disabled_actions
// policy of cfg. The default toolsets are threads.read, threads.write, media, accounts and ops.
// cfg.Tools resolves a named profile via ResolveToolsProfile and cannot be combined with
// cfg.Toolsets. cfg.Toolsets replaces the default set ("ig.*" expands to every toolset whose
// name starts with "ig."). An unknown toolset or profile name is a *config.KeyError. With
// cfg.ReadOnly (or cfg.Tools == "read"), tools of class write and destructive are removed
// after the toolset filter. Finally, cfg.Policy.DisabledActions are stripped.
func Enabled(reg []Entry, cfg config.Config) ([]Entry, error) {
	profile := strings.TrimSpace(cfg.Tools)
	if profile != "" && len(cfg.Toolsets) > 0 {
		return nil, &config.KeyError{
			Key:   "tools",
			Value: profile,
			Hint:  "cannot specify both tools and toolsets; use one or the other",
		}
	}

	readOnly := cfg.ReadOnly
	var selected []string
	if profile != "" {
		resolved, err := ResolveToolsProfile(profile, cfg.IGDM.Enabled)
		if err != nil {
			return nil, err
		}
		selected = resolved
		if profile == "read" {
			readOnly = true
		}
	} else {
		selected = cfg.Toolsets
		if len(selected) == 0 {
			selected = defaultToolsets
		}
	}

	known := make(map[string]bool, len(knownToolsets))
	for k := range knownToolsets {
		known[k] = true
	}
	for _, e := range reg {
		if e.Toolset != "" {
			known[e.Toolset] = true
		}
	}

	want := make(map[string]bool, len(selected))
	wantIG := false
	for _, raw := range selected {
		ts := strings.TrimSpace(raw)
		if ts == "ig.*" {
			wantIG = true
			continue
		}
		if !known[ts] {
			return nil, &config.KeyError{
				Key:   "toolsets",
				Value: ts,
				Hint:  toolsetsHint,
			}
		}
		want[ts] = true
	}

	if profile == "" {
		if cfg.IGDM.Enabled {
			want["ig.dm"] = true
		} else {
			delete(want, "ig.dm")
		}
		if cfg.IntelBYOK.Active() {
			want[ToolsetIntelBYOK] = true
		} else {
			delete(want, ToolsetIntelBYOK)
		}
	} else {
		if !cfg.IGDM.Enabled {
			delete(want, "ig.dm")
		}
		if profile == "all" && cfg.IntelBYOK.Active() {
			want[ToolsetIntelBYOK] = true
		} else {
			delete(want, ToolsetIntelBYOK)
		}
	}

	out := make([]Entry, 0, len(reg))
	for _, e := range reg {
		if e.Toolset == "ig.dm" && !cfg.IGDM.Enabled {
			continue
		}
		if isDoubleOptInAutoDMTool(e.Name) && !cfg.IGDM.AutoDMActive() {
			continue
		}
		if e.Toolset == ToolsetIntelBYOK && !cfg.IntelBYOK.Active() {
			continue
		}
		if !want[e.Toolset] && (!wantIG || !strings.HasPrefix(e.Toolset, "ig.") || e.Toolset == "ig.dm") {
			continue
		}
		if readOnly && (e.Class == ClassWrite || e.Class == ClassDestructive) {
			continue
		}
		out = append(out, e)
	}
	if len(cfg.Policy.DisabledActions) > 0 {
		out, _ = FilterDisabled(out, cfg.Policy.DisabledActions)
	}
	return out, nil
}

func isDoubleOptInAutoDMTool(name string) bool {
	switch name {
	case "ig_autodm_rule_list", "ig_autodm_rule_set",
		"ig_dm_flow_set", "ig_dm_flow_list", "ig_dm_flow_simulate", "ig_dm_flow_delete",
		"crm_leads_list", "crm_lead_delete":
		return true
	default:
		return false
	}
}
