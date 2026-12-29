package tools

const (
	// ToolsetIGModeration is the toolset name for Instagram moderation tools.
	ToolsetIGModeration = "ig.moderation"
	// ToolsetThreadsModeration is the toolset name for Threads moderation tools.
	ToolsetThreadsModeration = "threads.moderation"
)

// BatchCatalog returns the batch moderation tool definitions (STORY-27-02, STORY-27-03).
func BatchCatalog() []Entry {
	return []Entry{
		igBatchCommentActionsEntry(),
		threadsBatchReplyActionsEntry(),
	}
}

func batchItemOutcomeSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"index":     map[string]any{"type": "integer"},
			"op":        map[string]any{"type": "string"},
			"target_id": map[string]any{"type": "string"},
			"status":    map[string]any{"type": "string", "enum": []string{"succeeded", "failed", "unknown"}},
			"result_id": map[string]any{"type": "string"},
			"error":     map[string]any{"type": "string"},
		},
		"required":             []string{"index", "op", "target_id", "status"},
		"additionalProperties": false,
	}
}

func batchOutputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"op_id":           map[string]any{"type": "string"},
			"kind":            map[string]any{"type": "string"},
			"account":         map[string]any{"type": "string"},
			"phase":           map[string]any{"type": "string"},
			"confirm_channel": map[string]any{"type": "string"},
			"approval_url":    map[string]any{"type": "string"},
			"expires_at":      map[string]any{"type": "string"},
			"preview_text":    map[string]any{"type": "string"},
			"payload_digest":  map[string]any{"type": "string"},
			"planned_calls": map[string]any{
				"type":  "array",
				"items": map[string]any{"type": "string"},
			},
			"warnings": map[string]any{
				"type":  "array",
				"items": map[string]any{"type": "string"},
			},
			"outcomes": map[string]any{
				"type":  "array",
				"items": batchItemOutcomeSchema(),
			},
			"succeeded_count": map[string]any{"type": "integer"},
			"failed_count":    map[string]any{"type": "integer"},
			"unknown_count":   map[string]any{"type": "integer"},
		},
		"required":             []string{"phase"},
		"additionalProperties": false,
	}
}

func igBatchCommentActionsEntry() Entry {
	return Entry{
		Name:    "ig_batch_comment_actions",
		Toolset: ToolsetIGModeration,
		Class:   ClassWrite,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Execute 1 to 50 Instagram comment moderation actions (reply, comment, hide, unhide, delete, private_reply) sequentially with partial-failure isolation. Dynamically escalates to destructive human-only confirmation when any action is delete.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account": map[string]any{"type": "string"},
				"actions": map[string]any{
					"type":     "array",
					"minItems": MinBatchActions,
					"maxItems": MaxBatchActions,
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"op": map[string]any{
								"type": "string",
								"enum": []string{"reply", "comment", "hide", "unhide", "delete", "private_reply"},
							},
							"comment_id": map[string]any{"type": "string"},
							"media_id":   map[string]any{"type": "string"},
							"text":       map[string]any{"type": "string"},
						},
						"required":             []string{"op"},
						"additionalProperties": false,
					},
				},
				"dry_run": map[string]any{"type": "boolean"},
			},
			"required":             []string{"actions"},
			"additionalProperties": false,
		},
		OutputSchema: batchOutputSchema(),
	}
}

func threadsBatchReplyActionsEntry() Entry {
	return Entry{
		Name:    "threads_batch_reply_actions",
		Toolset: ToolsetThreadsModeration,
		Class:   ClassWrite,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Execute 1 to 50 Threads reply moderation actions (reply, hide, unhide, approve_pending, ignore_pending) sequentially with partial-failure isolation and per-reply quota tracking.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account": map[string]any{"type": "string"},
				"actions": map[string]any{
					"type":     "array",
					"minItems": MinBatchActions,
					"maxItems": MaxBatchActions,
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"op": map[string]any{
								"type": "string",
								"enum": []string{"reply", "hide", "unhide", "approve_pending", "ignore_pending"},
							},
							"reply_id": map[string]any{"type": "string"},
							"post_id":  map[string]any{"type": "string"},
							"text":     map[string]any{"type": "string"},
						},
						"required":             []string{"op"},
						"additionalProperties": false,
					},
				},
				"dry_run": map[string]any{"type": "boolean"},
			},
			"required":             []string{"actions"},
			"additionalProperties": false,
		},
		OutputSchema: batchOutputSchema(),
	}
}
