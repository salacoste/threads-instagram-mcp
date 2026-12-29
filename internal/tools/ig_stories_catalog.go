package tools

// ToolsetIGRead is the toolset name for read-only Instagram tools.
const ToolsetIGRead = "ig.read"

// IGStoriesTools returns the 2 Wave-13A-1 (v1.7.0) read-only Instagram Stories tool
// definitions: ig_list_stories (ToolsetIGRead) and ig_get_story_insights (ToolsetInsights).
func IGStoriesTools() []Entry {
	return []Entry{
		igListStoriesEntry(),
		igGetStoryInsightsEntry(),
	}
}

func igStoryItemSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id":                 map[string]any{"type": "string"},
			"media_type":         map[string]any{"type": "string"},
			"media_product_type": map[string]any{"type": "string"},
			"media_url":          map[string]any{"type": "string"},
			"thumbnail_url":      map[string]any{"type": "string"},
			"permalink":          map[string]any{"type": "string"},
			"timestamp":          map[string]any{"type": "string"},
			"caption":            igCaptionUntrustedSchema(),
			"shortcode":          map[string]any{"type": "string"},
		},
		"required":             []string{"id", "media_type"},
		"additionalProperties": false,
	}
}

func igListStoriesEntry() Entry {
	return Entry{
		Name:    "ig_list_stories",
		Toolset: ToolsetIGRead,
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   true,
		},
		Description: "List active (24-hour) Instagram Stories for a professional account with opaque cursor pagination. Story captions are wrapped as untrusted content.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account": map[string]any{"type": "string"},
				"limit":   map[string]any{"type": "integer", "minimum": 1, "maximum": MaxIGListStoriesLimit},
				"cursor":  map[string]any{"type": "string"},
				"format":  map[string]any{"type": "string", "enum": []string{"json", "compact"}},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"items":       map[string]any{"type": "array", "items": igStoryItemSchema()},
				"next_cursor": map[string]any{"type": "string"},
			},
			"required":             []string{"items"},
			"additionalProperties": false,
		},
	}
}

func igGetStoryInsightsEntry() Entry {
	return Entry{
		Name:    "ig_get_story_insights",
		Toolset: ToolsetInsights,
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   true,
		},
		Description: "Fetch official Instagram Graph API insights for an active (24-hour) Story. Defaults to views, reach, replies, shares, and navigation; retired metrics (impressions, plays) are rejected with a migration hint.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":  map[string]any{"type": "string"},
				"story_id": map[string]any{"type": "string", "minLength": 1},
				"metrics": map[string]any{
					"type":  "array",
					"items": map[string]any{"type": "string"},
				},
				"format": map[string]any{"type": "string", "enum": []string{"json", "compact"}},
			},
			"required":             []string{"story_id"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"story_id": map[string]any{"type": "string"},
				"scope":    map[string]any{"type": "string", "enum": []string{"story"}},
				"values": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"metric": map[string]any{"type": "string"},
							"period": map[string]any{"type": "string"},
							"value":  map[string]any{"type": "integer"},
							"breakdown_values": map[string]any{
								"type": "array",
								"items": map[string]any{
									"type": "object",
									"properties": map[string]any{
										"dimension": map[string]any{"type": "string"},
										"keys": map[string]any{
											"type":                 "object",
											"additionalProperties": map[string]any{"type": "string"},
										},
										"key":   map[string]any{"type": "string"},
										"value": map[string]any{"type": "integer"},
									},
									"required":             []string{"value"},
									"additionalProperties": false,
								},
							},
						},
						"required":             []string{"metric"},
						"additionalProperties": false,
					},
				},
				"warnings": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"code":    map[string]any{"type": "string"},
							"group":   map[string]any{"type": "string"},
							"metrics": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
							"message": map[string]any{"type": "string"},
						},
						"required":             []string{"code", "message"},
						"additionalProperties": false,
					},
				},
			},
			"required":             []string{"story_id", "scope", "values"},
			"additionalProperties": false,
		},
	}
}
