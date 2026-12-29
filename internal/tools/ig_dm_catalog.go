package tools

// IGDMCatalog returns the Instagram Direct Messaging tool definitions in toolset ig.dm.
// These entries are intentionally separate from Catalog() and MUST only be registered when
// Config.IGDM.Enabled is true (STORY-20-02, FR-123 AC1, STORY-23-01, STORY-30-01).
func IGDMCatalog() []Entry {
	return []Entry{
		igDMGetThreadEntry(),
		igDMListThreadsEntry(),
		igDMSendEntry(),
		DMProfileCatalogEntry(),
		igPrivateReplyEntry(),
	}
}

func igDMWindowSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"standard_open":         map[string]any{"type": "boolean"},
			"standard_closes_at":    map[string]any{"type": "string"},
			"human_agent_closes_at": map[string]any{"type": "string"},
		},
		"required":             []string{"standard_open"},
		"additionalProperties": false,
	}
}

func igDMParticipantSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"igsid":    map[string]any{"type": "string"},
			"username": igCommentTextUntrustedSchema(),
		},
		"required":             []string{"igsid"},
		"additionalProperties": false,
	}
}

func igDMListThreadsEntry() Entry {
	return Entry{
		Name:    "ig_dm_list_threads",
		Toolset: "ig.dm",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "List Instagram Direct Messaging conversation threads with reply window status (no message bodies). Requires --enable-ig-dm.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account": map[string]any{"type": "string"},
				"cursor":  map[string]any{"type": "string"},
				"limit":   map[string]any{"type": "integer", "minimum": 1, "maximum": 25},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"threads": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"thread_id":            map[string]any{"type": "string"},
							"participant":          igDMParticipantSchema(),
							"updated_at":           map[string]any{"type": "string"},
							"last_user_message_at": map[string]any{"type": "string"},
							"window":               igDMWindowSchema(),
						},
						"required":             []string{"thread_id", "participant", "updated_at", "window"},
						"additionalProperties": false,
					},
				},
				"next_cursor": map[string]any{"type": "string"},
			},
			"required":             []string{"threads"},
			"additionalProperties": false,
		},
	}
}

func igDMGetThreadEntry() Entry {
	return Entry{
		Name:    "ig_dm_get_thread",
		Toolset: "ig.dm",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Fetch messages of one Instagram Direct Messaging thread (newest first) with reply window status. All message text is wrapped as untrusted content. Requires --enable-ig-dm.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":   map[string]any{"type": "string"},
				"thread_id": map[string]any{"type": "string", "minLength": 1},
				"limit":     map[string]any{"type": "integer", "minimum": 1, "maximum": 50},
			},
			"required":             []string{"thread_id"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"thread_id": map[string]any{"type": "string"},
				"messages": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"id":   map[string]any{"type": "string"},
							"from": map[string]any{"type": "string", "enum": []string{"user", "business"}},
							"text": igCommentTextUntrustedSchema(),
							"at":   map[string]any{"type": "string"},
						},
						"required":             []string{"id", "from", "text", "at"},
						"additionalProperties": false,
					},
				},
				"window": igDMWindowSchema(),
			},
			"required":             []string{"thread_id", "messages", "window"},
			"additionalProperties": false,
		},
	}
}

func igDMSendEntry() Entry {
	return Entry{
		Name:    "ig_dm_send",
		Toolset: "ig.dm",
		Class:   ClassWrite,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Send a text or rich Instagram Direct Message reply (optional quick_replies, reply_to_mid, reaction, or media_attachment) inside an open reply window after human confirmation. Requires --enable-ig-dm.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":         map[string]any{"type": "string"},
				"thread_id":       map[string]any{"type": "string", "minLength": 1},
				"recipient_igsid": map[string]any{"type": "string", "minLength": 1},
				"text":            map[string]any{"type": "string", "minLength": 1, "maxLength": 1000},
				"human_agent":     map[string]any{"type": "boolean"},
				"quick_replies": map[string]any{
					"type":     "array",
					"maxItems": MaxIGDMQuickReplies,
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"title":   map[string]any{"type": "string", "minLength": 1, "maxLength": MaxIGDMQuickReplyTitleRunes},
							"payload": map[string]any{"type": "string", "minLength": 1},
						},
						"required":             []string{"title", "payload"},
						"additionalProperties": false,
					},
				},
				"reply_to_mid": map[string]any{"type": "string", "minLength": 1},
				"reaction": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"action": map[string]any{"type": "string", "enum": []string{"react", "unreact"}},
						"mid":    map[string]any{"type": "string", "minLength": 1},
						"emoji":  map[string]any{"type": "string"},
					},
					"required":             []string{"action", "mid"},
					"additionalProperties": false,
				},
				"media_attachment": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"type": map[string]any{"type": "string", "enum": []string{"image", "video", "audio"}},
						"url":  map[string]any{"type": "string", "minLength": 1},
					},
					"required":             []string{"type", "url"},
					"additionalProperties": false,
				},
				"dry_run": map[string]any{"type": "boolean"},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"op_id":           map[string]any{"type": "string"},
				"kind":            map[string]any{"type": "string"},
				"account":         map[string]any{"type": "string"},
				"phase":           map[string]any{"type": "string"},
				"confirm_channel": map[string]any{"type": "string"},
				"message_id":      map[string]any{"type": "string"},
				"thread_id":       map[string]any{"type": "string"},
				"recipient_igsid": map[string]any{"type": "string"},
				"tag":             map[string]any{"type": "string"},
				"approval_url":    map[string]any{"type": "string"},
				"expires_at":      map[string]any{"type": "string"},
				"preview_text":    map[string]any{"type": "string"},
				"payload_digest":  map[string]any{"type": "string"},
				"planned_calls": map[string]any{
					"type":  "array",
					"items": map[string]any{"type": "string"},
				},
			},
			"required":             []string{"phase"},
			"additionalProperties": false,
		},
	}
}

func igPrivateReplyEntry() Entry {
	return Entry{
		Name:    "ig_private_reply",
		Toolset: "ig.dm",
		Class:   ClassWrite,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Send a one-time private Instagram Direct Message reply to a comment within Meta's 7-day window after human confirmation. Requires --enable-ig-dm.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":    map[string]any{"type": "string"},
				"comment_id": map[string]any{"type": "string", "minLength": 1},
				"text":       map[string]any{"type": "string", "minLength": 1, "maxLength": 1000},
				"dry_run":    map[string]any{"type": "boolean"},
			},
			"required":             []string{"comment_id", "text"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"op_id":           map[string]any{"type": "string"},
				"kind":            map[string]any{"type": "string"},
				"account":         map[string]any{"type": "string"},
				"phase":           map[string]any{"type": "string"},
				"confirm_channel": map[string]any{"type": "string"},
				"message_id":      map[string]any{"type": "string"},
				"comment_id":      map[string]any{"type": "string"},
				"approval_url":    map[string]any{"type": "string"},
				"expires_at":      map[string]any{"type": "string"},
				"preview_text":    map[string]any{"type": "string"},
				"payload_digest":  map[string]any{"type": "string"},
				"planned_calls": map[string]any{
					"type":  "array",
					"items": map[string]any{"type": "string"},
				},
			},
			"required":             []string{"phase"},
			"additionalProperties": false,
		},
	}
}
