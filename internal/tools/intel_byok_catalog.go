package tools

// ToolsetIntelBYOK is the double-opt-in toolset name for the neutral /v1 BYOK
// external enrichment adapter (EPIC-36 / FR-328, FR-329).
const ToolsetIntelBYOK = "intel.byok"

// IntelBYOKTools returns the 1 Wave-12 (v1.6.0) EPIC-36 external enrichment tool
// definition in ToolsetIntelBYOK. It is registered ONLY when --enable-intel-byok,
// --intel-byok-ack, --enrichment-provider-url, and a non-empty allowlist are active.
func IntelBYOKTools() []Entry {
	return []Entry{
		intelBYOKEnrichEntry(),
	}
}

func intelBYOKEnrichEntry() Entry {
	return Entry{
		Name:    "intel_byok_enrich",
		Toolset: ToolsetIntelBYOK,
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   true,
		},
		Description: "Query an operator-configured external enrichment provider over the neutral /v1 JSON contract (profile_lookup, recent_posts, or topic_search). Requires --enable-intel-byok, --intel-byok-ack, --enrichment-provider-url, and --enrichment-provider-allow-hosts. All free-text output is untrusted (source=byok_enrichment).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"operation": map[string]any{
					"type": "string",
					"enum": []string{"profile_lookup", "recent_posts", "topic_search"},
				},
				"platform": map[string]any{
					"type": "string",
					"enum": []string{"instagram", "threads"},
				},
				"handle": map[string]any{
					"type": "string",
				},
				"query": map[string]any{
					"type": "string",
				},
				"limit": map[string]any{
					"type":    "integer",
					"minimum": 1,
					"maximum": 25,
				},
				"cursor": map[string]any{
					"type": "string",
				},
				"save_snapshot_watchlist_id": map[string]any{
					"type": "string",
				},
			},
			"required":             []string{"operation", "platform"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"operation":         map[string]any{"type": "string"},
				"platform":          map[string]any{"type": "string"},
				"provider":          map[string]any{"type": "string"},
				"source":            map[string]any{"type": "string"},
				"compliance_notice": map[string]any{"type": "string"},
				"profile":           map[string]any{"type": "object"},
				"posts_page":        map[string]any{"type": "object"},
				"snapshot_saved":    map[string]any{"type": "boolean"},
				"snapshot_id":       map[string]any{"type": "string"},
			},
			"required":             []string{"operation", "platform", "provider", "source", "compliance_notice"},
			"additionalProperties": false,
		},
	}
}
