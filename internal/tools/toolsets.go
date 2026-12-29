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
}

const toolsetsHint = "use one or more of: accounts, audit, drafts, ig.*, insights, media, ops, threads.delete, threads.moderation, threads.read, threads.write"

// Enabled filters reg by the toolsets and read-only switch of cfg. The default toolsets are
// threads.read, threads.write, media, accounts and ops. cfg.Toolsets replaces the default
// set ("ig.*" expands to every toolset whose name starts with "ig."). An unknown toolset
// name is a *config.KeyError on key "toolsets". With cfg.ReadOnly, tools of class write
// and destructive are removed after the toolset filter.
func Enabled(reg []Entry, cfg config.Config) ([]Entry, error) {
	selected := cfg.Toolsets
	if len(selected) == 0 {
		selected = defaultToolsets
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

	if cfg.IGDM.Enabled {
		want["ig.dm"] = true
	} else {
		delete(want, "ig.dm")
	}

	out := make([]Entry, 0, len(reg))
	for _, e := range reg {
		if e.Toolset == "ig.dm" && !cfg.IGDM.Enabled {
			continue
		}
		if !want[e.Toolset] && (!wantIG || !strings.HasPrefix(e.Toolset, "ig.") || e.Toolset == "ig.dm") {
			continue
		}
		if cfg.ReadOnly && (e.Class == ClassWrite || e.Class == ClassDestructive) {
			continue
		}
		out = append(out, e)
	}
	return out, nil
}
