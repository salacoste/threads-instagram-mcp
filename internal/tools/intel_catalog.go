package tools

// ToolsetIntel is the opt-in toolset name for official-API competitor watchlists,
// longitudinal benchmarking, Meta oEmbed lookup, and swipe-file inspiration tools (EPIC-33).
const ToolsetIntel = "intel"

// IntelCatalog returns the 6 Wave-10 official-API competitor intelligence and
// inspiration swipe-file tool definitions (EPIC-33: STORY-33-01..33-03).
// All 6 tools are ClassRead or ClassLocal so they remain usable under --readonly and --dry-run.
func IntelCatalog() []Entry {
	return []Entry{
		intelWatchlistManageEntry(),
		intelWatchlistSyncEntry(),
		intelWatchlistBenchmarkEntry(),
		intelOEmbedLookupEntry(),
		intelInspirationManageEntry(),
		intelInspirationListEntry(),
	}
}

func watchlistObjectSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id":              map[string]any{"type": "string"},
			"account_id":      map[string]any{"type": "string"},
			"platform":        map[string]any{"type": "string", "enum": []string{"instagram", "threads"}},
			"target_username": map[string]any{"type": "string"},
			"status":          map[string]any{"type": "string", "enum": []string{"active", "paused", "error"}},
			"cadence_hours":   map[string]any{"type": "integer"},
			"last_synced_at":  map[string]any{"type": "string"},
			"next_sync_at":    map[string]any{"type": "string"},
			"last_error":      map[string]any{"type": "string"},
			"created_at":      map[string]any{"type": "string"},
			"updated_at":      map[string]any{"type": "string"},
		},
		"required":             []string{"id", "account_id", "platform", "target_username", "status", "cadence_hours", "created_at", "updated_at"},
		"additionalProperties": false,
	}
}

func inspirationObjectSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id":              map[string]any{"type": "string"},
			"platform":        map[string]any{"type": "string", "enum": []string{"instagram", "threads"}},
			"url":             map[string]any{"type": "string"},
			"notes":           map[string]any{"type": "string"},
			"tags":            map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"oembed_enriched": map[string]any{"type": "boolean"},
			"oembed_meta":     map[string]any{"type": "object"},
			"pinned":          map[string]any{"type": "boolean"},
			"expires_at":      map[string]any{"type": "string"},
			"created_at":      map[string]any{"type": "string"},
			"updated_at":      map[string]any{"type": "string"},
			"untrusted": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"untrusted":       map[string]any{"type": "boolean"},
					"source":          map[string]any{"type": "string"},
					"notice":          map[string]any{"type": "string"},
					"author_username": map[string]any{"type": "string"},
					"title":           map[string]any{"type": "string"},
				},
				"required":             []string{"untrusted", "source", "notice"},
				"additionalProperties": false,
			},
		},
		"required":             []string{"id", "platform", "tags", "oembed_enriched", "pinned", "created_at", "updated_at", "untrusted"},
		"additionalProperties": false,
	}
}

func intelWatchlistManageEntry() Entry {
	return Entry{
		Name:    "intel_watchlist_manage",
		Toolset: ToolsetIntel,
		Class:   ClassLocal,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   false,
		},
		Description: "Add, pause, resume, remove (with cascade snapshot erasure), or list principal-scoped Instagram/Threads competitor watchlists (max 25 active per principal; zero Meta API calls).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action":          map[string]any{"type": "string", "enum": []string{"add", "pause", "resume", "remove", "list"}},
				"watchlist_id":    map[string]any{"type": "string"},
				"platform":        map[string]any{"type": "string", "enum": []string{"instagram", "threads"}},
				"account":         map[string]any{"type": "string"},
				"target_username": map[string]any{"type": "string"},
				"cadence_hours":   map[string]any{"type": "integer", "minimum": 6, "maximum": 168},
				"status":          map[string]any{"type": "string", "enum": []string{"active", "paused", "error"}},
			},
			"required":             []string{"action"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action":     map[string]any{"type": "string"},
				"watchlist":  watchlistObjectSchema(),
				"watchlists": map[string]any{"type": "array", "items": watchlistObjectSchema()},
				"removed":    map[string]any{"type": "boolean"},
			},
			"required":             []string{"action"},
			"additionalProperties": false,
		},
	}
}

func intelWatchlistSyncEntry() Entry {
	return Entry{
		Name:    "intel_watchlist_sync",
		Toolset: ToolsetIntel,
		Class:   ClassLocal,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Run quota-guarded official-API longitudinal sync for one or all active competitor watchlists, storing numeric metrics separately from 30d-scrubbable text snapshots.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"watchlist_id": map[string]any{"type": "string"},
				"platform":     map[string]any{"type": "string", "enum": []string{"instagram", "threads"}},
				"dry_run":      map[string]any{"type": "boolean"},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"phase":    map[string]any{"type": "string"},
				"synced":   map[string]any{"type": "integer"},
				"deferred": map[string]any{"type": "integer"},
				"errors":   map[string]any{"type": "integer"},
				"outcomes": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"watchlist_id":    map[string]any{"type": "string"},
							"platform":        map[string]any{"type": "string"},
							"target_username": map[string]any{"type": "string"},
							"status":          map[string]any{"type": "string"},
							"snapshot_id":     map[string]any{"type": "string"},
							"followers_count": map[string]any{"type": "integer"},
							"media_count":     map[string]any{"type": "integer"},
							"fallback_used":   map[string]any{"type": "boolean"},
							"deferred":        map[string]any{"type": "boolean"},
							"defer_until":     map[string]any{"type": "string"},
							"defer_reason":    map[string]any{"type": "string"},
							"error_code":      map[string]any{"type": "string"},
							"error_message":   map[string]any{"type": "string"},
							"next_sync_at":    map[string]any{"type": "string"},
						},
						"required":             []string{"watchlist_id", "status"},
						"additionalProperties": false,
					},
				},
			},
			"required":             []string{"phase", "synced", "deferred", "errors", "outcomes"},
			"additionalProperties": false,
		},
	}
}

func intelWatchlistBenchmarkEntry() Entry {
	return Entry{
		Name:    "intel_watchlist_benchmark",
		Toolset: ToolsetIntel,
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   false,
		},
		Description: "Compute 0-Meta-call longitudinal competitor velocity, cadence, format mix, apples-to-apples engagement rate, breakout outliers (>=2.0x median), and optional own-account benchmark join.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"platform":          map[string]any{"type": "string", "enum": []string{"instagram", "threads"}},
				"watchlist_ids":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "maxItems": 25},
				"window_days":       map[string]any{"type": "integer", "enum": []int{7, 30, 90}},
				"benchmark_account": map[string]any{"type": "string"},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"window_days":  map[string]any{"type": "integer"},
				"generated_at": map[string]any{"type": "string"},
				"competitors":  map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
				"own_account":  map[string]any{"type": "object"},
				"cohort":       map[string]any{"type": "object"},
			},
			"required":             []string{"window_days", "generated_at", "competitors", "cohort"},
			"additionalProperties": false,
		},
	}
}

func intelOEmbedLookupEntry() Entry {
	return Entry{
		Name:    "intel_oembed_lookup",
		Toolset: ToolsetIntel,
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   true,
		},
		Description: "Resolve official Meta oEmbed metadata for an allowlisted Instagram or Threads public post URL with omitscript=true and raw HTML completely discarded.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"url":     map[string]any{"type": "string", "minLength": 1},
				"account": map[string]any{"type": "string"},
			},
			"required":             []string{"url"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"platform":         map[string]any{"type": "string", "enum": []string{"instagram", "threads"}},
				"canonical_url":    map[string]any{"type": "string"},
				"author_id":        map[string]any{"type": "string"},
				"thumbnail_url":    map[string]any{"type": "string"},
				"thumbnail_width":  map[string]any{"type": "integer"},
				"thumbnail_height": map[string]any{"type": "integer"},
				"media_id":         map[string]any{"type": "string"},
				"untrusted": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"untrusted":     map[string]any{"type": "boolean"},
						"source":        map[string]any{"type": "string"},
						"notice":        map[string]any{"type": "string"},
						"author_name":   map[string]any{"type": "string"},
						"provider_name": map[string]any{"type": "string"},
						"title":         map[string]any{"type": "string"},
					},
					"required":             []string{"untrusted", "source", "notice"},
					"additionalProperties": false,
				},
			},
			"required":             []string{"platform", "canonical_url", "untrusted"},
			"additionalProperties": false,
		},
	}
}

func intelInspirationManageEntry() Entry {
	return Entry{
		Name:    "intel_inspiration_manage",
		Toolset: ToolsetIntel,
		Class:   ClassLocal,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Save, tag/pin, or delete principal-scoped inspiration swipe-file items with optional official Meta oEmbed enrichment (graceful oembed_enriched=false fallback, zero HTML scraping).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action":          map[string]any{"type": "string", "enum": []string{"save", "tag", "delete"}},
				"id":              map[string]any{"type": "string"},
				"platform":        map[string]any{"type": "string", "enum": []string{"instagram", "threads"}},
				"account":         map[string]any{"type": "string"},
				"url":             map[string]any{"type": "string"},
				"author_username": map[string]any{"type": "string"},
				"title":           map[string]any{"type": "string", "maxLength": 200},
				"notes":           map[string]any{"type": "string", "maxLength": 2000},
				"tags":            map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "maxItems": 10},
				"pinned":          map[string]any{"type": "boolean"},
				"enrich_oembed":   map[string]any{"type": "boolean"},
			},
			"required":             []string{"action"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action":          map[string]any{"type": "string"},
				"item":            inspirationObjectSchema(),
				"deleted":         map[string]any{"type": "boolean"},
				"oembed_enriched": map[string]any{"type": "boolean"},
				"oembed_warning":  map[string]any{"type": "string"},
			},
			"required":             []string{"action"},
			"additionalProperties": false,
		},
	}
}

func intelInspirationListEntry() Entry {
	return Entry{
		Name:    "intel_inspiration_list",
		Toolset: ToolsetIntel,
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   false,
		},
		Description: "List principal-scoped inspiration swipe-file items with optional platform, tag, pinned, cursor, and json|compact format filters (zero Meta API calls).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"platform": map[string]any{"type": "string", "enum": []string{"instagram", "threads"}},
				"tag":      map[string]any{"type": "string"},
				"pinned":   map[string]any{"type": "boolean"},
				"limit":    map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
				"cursor":   map[string]any{"type": "string"},
				"format":   map[string]any{"type": "string", "enum": []string{"json", "compact"}},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"items":       map[string]any{"type": "array", "items": inspirationObjectSchema()},
				"next_cursor": map[string]any{"type": "string"},
			},
			"required":             []string{"items"},
			"additionalProperties": false,
		},
	}
}
