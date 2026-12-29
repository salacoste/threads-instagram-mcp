package tools

// IntelV15Tools returns the 4 Wave-11 (v1.5.0) EPIC-35 intelligence tool definitions
// in ToolsetIntel: budget-smart trend radars, Meta Ad Library search, and unified
// intelligence quota status (STORY-35-01..35-03).
func IntelV15Tools() []Entry {
	return []Entry{
		intelTrendRadarManageEntry(),
		intelTrendRadarEntry(),
		metaAdLibrarySearchEntry(),
		intelQuotaStatusEntry(),
	}
}

func trendRadarObjectSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id":                  map[string]any{"type": "string"},
			"account_id":          map[string]any{"type": "string"},
			"platform":            map[string]any{"type": "string", "enum": []string{"instagram", "threads"}},
			"kind":                map[string]any{"type": "string", "enum": []string{"ig_hashtag", "threads_keyword"}},
			"query":               map[string]any{"type": "string"},
			"search_mode":         map[string]any{"type": "string", "enum": []string{"top", "recent"}},
			"poll_interval_hours": map[string]any{"type": "integer"},
			"status":              map[string]any{"type": "string", "enum": []string{"active", "paused"}},
			"resolved_hashtag_id": map[string]any{"type": "string"},
			"last_polled_at":      map[string]any{"type": "string"},
			"created_at":          map[string]any{"type": "string"},
			"updated_at":          map[string]any{"type": "string"},
		},
		"required":             []string{"id", "account_id", "platform", "kind", "query", "search_mode", "poll_interval_hours", "status", "created_at", "updated_at"},
		"additionalProperties": false,
	}
}

func intelTrendRadarManageEntry() Entry {
	return Entry{
		Name:    "intel_trend_radar_manage",
		Toolset: ToolsetIntel,
		Class:   ClassLocal,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   false,
		},
		Description: "Add, pause, resume, remove, or list principal-scoped Instagram hashtag and Threads keyword trend radars (budget-smart polling; zero Meta API calls on manage).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action":              map[string]any{"type": "string", "enum": []string{"add", "pause", "resume", "remove", "list"}},
				"radar_id":            map[string]any{"type": "string"},
				"platform":            map[string]any{"type": "string", "enum": []string{"instagram", "threads"}},
				"kind":                map[string]any{"type": "string", "enum": []string{"ig_hashtag", "threads_keyword"}},
				"account":             map[string]any{"type": "string"},
				"query":               map[string]any{"type": "string"},
				"search_mode":         map[string]any{"type": "string", "enum": []string{"top", "recent"}},
				"poll_interval_hours": map[string]any{"type": "integer", "minimum": 6, "maximum": 168},
				"status":              map[string]any{"type": "string", "enum": []string{"active", "paused"}},
			},
			"required":             []string{"action"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action":  map[string]any{"type": "string"},
				"radar":   trendRadarObjectSchema(),
				"radars":  map[string]any{"type": "array", "items": trendRadarObjectSchema()},
				"removed": map[string]any{"type": "boolean"},
			},
			"required":             []string{"action"},
			"additionalProperties": false,
		},
	}
}

func intelTrendRadarEntry() Entry {
	return Entry{
		Name:    "intel_trend_radar",
		Toolset: ToolsetIntel,
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   true,
		},
		Description: "Read or budget-guardedly refresh deterministic trend radar clustering reports (format mix, untrusted opening hooks, co-occurring hashtags, rising n-grams, and engagement outliers).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"radar_id": map[string]any{"type": "string"},
				"refresh":  map[string]any{"type": "boolean"},
				"limit":    map[string]any{"type": "integer", "minimum": 1, "maximum": 50},
				"format":   map[string]any{"type": "string", "enum": []string{"json", "compact"}},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"radars": map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
			},
			"required":             []string{"radars"},
			"additionalProperties": false,
		},
	}
}

func metaAdLibrarySearchEntry() Entry {
	return Entry{
		Name:    "meta_ad_library_search",
		Toolset: ToolsetIntel,
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   true,
		},
		Description: "Search Meta's official Ad Library API (ads_archive) with creative longevity (days_active), EU/UK DSA transparency fields, token-stripped snapshot URLs, and mandatory coverage disclaimer.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"ad_reached_countries": map[string]any{
					"type":     "array",
					"minItems": 1,
					"items":    map[string]any{"type": "string", "minLength": 2, "maxLength": 2},
				},
				"search_terms":    map[string]any{"type": "string"},
				"search_page_ids": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"ad_type": map[string]any{
					"type": "string",
					"enum": []string{"ALL", "POLITICAL_AND_ISSUE_ADS", "HOUSING_ADS", "EMPLOYMENT_ADS", "CREDIT_ADS"},
				},
				"ad_active_status": map[string]any{
					"type": "string",
					"enum": []string{"ACTIVE", "INACTIVE", "ALL"},
				},
				"publisher_platforms": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "string",
						"enum": []string{"INSTAGRAM", "FACEBOOK", "THREADS", "AUDIENCE_NETWORK", "MESSENGER"},
					},
				},
				"media_type": map[string]any{
					"type": "string",
					"enum": []string{"ALL", "IMAGE", "VIDEO", "MEME", "NONE"},
				},
				"ad_delivery_date_min": map[string]any{"type": "string"},
				"ad_delivery_date_max": map[string]any{"type": "string"},
				"limit":                map[string]any{"type": "integer", "minimum": 1, "maximum": 50},
				"cursor":               map[string]any{"type": "string"},
				"account":              map[string]any{"type": "string"},
				"format":               map[string]any{"type": "string", "enum": []string{"json", "compact"}},
			},
			"required":             []string{"ad_reached_countries"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"ads":                 map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
				"next_cursor":         map[string]any{"type": "string"},
				"coverage_disclaimer": map[string]any{"type": "string"},
				"token_source":        map[string]any{"type": "string"},
			},
			"required":             []string{"ads", "coverage_disclaimer"},
			"additionalProperties": false,
		},
	}
}

func intelQuotaStatusEntry() Entry {
	return Entry{
		Name:    "intel_quota_status",
		Toolset: ToolsetIntel,
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   false,
		},
		Description: "Report unified intelligence quota headroom across Instagram 30/7d hashtag budget (with 5-slot reserve floor), IG BUC utilization, Threads 24h keyword_search/profile_lookup buckets, active watchlists/radars, Ad Library, and oEmbed readiness.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":         map[string]any{"type": "string"},
				"ig_account":      map[string]any{"type": "string"},
				"threads_account": map[string]any{"type": "string"},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"ig_hashtag_budget":      map[string]any{"type": "object"},
				"ig_buc_usage":           map[string]any{"type": "object"},
				"threads_keyword_search": map[string]any{"type": "object"},
				"threads_profile_lookup": map[string]any{"type": "object"},
				"active_watchlists":      map[string]any{"type": "integer"},
				"active_radars":          map[string]any{"type": "integer"},
				"ad_library_ready":       map[string]any{"type": "boolean"},
				"oembed_ready":           map[string]any{"type": "boolean"},
				"byok_enabled":           map[string]any{"type": "boolean"},
				"generated_at":           map[string]any{"type": "string"},
			},
			"required":             []string{"ig_hashtag_budget", "ig_buc_usage", "threads_keyword_search", "threads_profile_lookup", "active_watchlists", "active_radars", "ad_library_ready", "oembed_ready", "byok_enabled", "generated_at"},
			"additionalProperties": false,
		},
	}
}
