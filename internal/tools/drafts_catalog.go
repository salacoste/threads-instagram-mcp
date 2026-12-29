package tools

// ToolsetDrafts is the toolset name for local-first drafts and idea bank tools (EPIC-26).
const ToolsetDrafts = "drafts"

// DraftsCatalog returns the 4 local-first draft & idea bank tool definitions
// (EPIC-26: STORY-26-01, STORY-26-02, STORY-26-03).
func DraftsCatalog() []Entry {
	return []Entry{
		draftSaveEntry(),
		draftListEntry(),
		draftDeleteEntry(),
		draftPromoteEntry(),
	}
}

func draftObjectSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id":                 map[string]any{"type": "string"},
			"platform":           map[string]any{"type": "string", "enum": []string{"threads", "instagram"}},
			"account":            map[string]any{"type": "string"},
			"status":             map[string]any{"type": "string", "enum": []string{"idea", "ready", "promoted"}},
			"title":              map[string]any{"type": "string"},
			"payload":            map[string]any{"type": "object"},
			"tags":               map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"notes":              map[string]any{"type": "string"},
			"target_schedule_at": map[string]any{"type": "string"},
			"promoted_op_id":     map[string]any{"type": "string"},
			"created_at":         map[string]any{"type": "string"},
			"updated_at":         map[string]any{"type": "string"},
		},
		"required":             []string{"id", "platform", "status", "payload", "tags", "created_at", "updated_at"},
		"additionalProperties": false,
	}
}

func draftLintIssueSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"code":     map[string]any{"type": "string"},
			"severity": map[string]any{"type": "string", "enum": []string{"warning", "error"}},
			"field":    map[string]any{"type": "string"},
			"message":  map[string]any{"type": "string"},
			"details":  map[string]any{"type": "object"},
		},
		"required":             []string{"code", "severity", "message"},
		"additionalProperties": false,
	}
}

func draftLintReportSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"ok":       map[string]any{"type": "boolean"},
			"warnings": map[string]any{"type": "array", "items": draftLintIssueSchema()},
			"errors":   map[string]any{"type": "array", "items": draftLintIssueSchema()},
			"stats": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"char_count":     map[string]any{"type": "integer"},
					"byte_count":     map[string]any{"type": "integer"},
					"char_limit":     map[string]any{"type": "integer"},
					"hashtag_count":  map[string]any{"type": "integer"},
					"max_similarity": map[string]any{"type": "number"},
					"similar_id":     map[string]any{"type": "string"},
				},
				"required":             []string{"char_count", "byte_count", "char_limit"},
				"additionalProperties": false,
			},
		},
		"required":             []string{"ok", "warnings", "errors", "stats"},
		"additionalProperties": false,
	}
}

func draftSaveEntry() Entry {
	return Entry{
		Name:    "draft_save",
		Toolset: ToolsetDrafts,
		Class:   ClassLocal,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   false,
		},
		Description: "Create or update a local-first draft or idea for Threads or Instagram and run deterministic pre-publish linting (zero Meta API calls).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":                 map[string]any{"type": "string"},
				"platform":           map[string]any{"type": "string", "enum": []string{"threads", "instagram"}},
				"account":            map[string]any{"type": "string"},
				"status":             map[string]any{"type": "string", "enum": []string{"idea", "ready"}},
				"title":              map[string]any{"type": "string", "maxLength": 120},
				"payload":            map[string]any{"type": "object"},
				"tags":               map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "maxItems": 10},
				"notes":                 map[string]any{"type": "string", "maxLength": 2000},
				"target_schedule_at":    map[string]any{"type": "string"},
				"source_inspiration_id": map[string]any{"type": "string"},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"draft":   draftObjectSchema(),
				"lint":    draftLintReportSchema(),
				"created": map[string]any{"type": "boolean"},
			},
			"required":             []string{"draft", "lint", "created"},
			"additionalProperties": false,
		},
	}
}

func draftListEntry() Entry {
	return Entry{
		Name:    "draft_list",
		Toolset: ToolsetDrafts,
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   false,
		},
		Description: "List local-first drafts and ideas owned by the current principal, newest first (zero Meta API calls).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"platform": map[string]any{"type": "string", "enum": []string{"threads", "instagram"}},
				"status":   map[string]any{"type": "string", "enum": []string{"idea", "ready", "promoted"}},
				"account":  map[string]any{"type": "string"},
				"tag":      map[string]any{"type": "string"},
				"limit":    map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
				"cursor":   map[string]any{"type": "string"},
				"format":   map[string]any{"type": "string", "enum": []string{"json", "compact"}},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"drafts":      map[string]any{"type": "array", "items": draftObjectSchema()},
				"next_cursor": map[string]any{"type": "string"},
			},
			"required":             []string{"drafts"},
			"additionalProperties": false,
		},
	}
}

func draftDeleteEntry() Entry {
	return Entry{
		Name:    "draft_delete",
		Toolset: ToolsetDrafts,
		Class:   ClassLocal,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   false,
		},
		Description: "Idempotently delete a local-first draft owned by the current principal (zero Meta API calls).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id": map[string]any{"type": "string", "minLength": 1},
			},
			"required":             []string{"id"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":      map[string]any{"type": "string"},
				"deleted": map[string]any{"type": "boolean"},
			},
			"required":             []string{"id", "deleted"},
			"additionalProperties": false,
		},
	}
}

func draftPromoteEntry() Entry {
	return Entry{
		Name:    "draft_promote",
		Toolset: ToolsetDrafts,
		Class:   ClassWrite,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Promote a local draft into threads_post or ig_publish through the full confirmation gate, quota guard, and durable operation FSM.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":          map[string]any{"type": "string", "minLength": 1},
				"account":     map[string]any{"type": "string"},
				"schedule_at": map[string]any{"type": "string"},
				"dry_run":     map[string]any{"type": "boolean"},
			},
			"required":             []string{"id"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"draft_id": map[string]any{"type": "string"},
				"platform": map[string]any{"type": "string", "enum": []string{"threads", "instagram"}},
				"promoted": map[string]any{"type": "boolean"},
				"op_id":    map[string]any{"type": "string"},
				"phase":    map[string]any{"type": "string"},
				"result":   map[string]any{"type": "object"},
			},
			"required":             []string{"draft_id", "platform", "promoted", "phase"},
			"additionalProperties": false,
		},
	}
}
