package tools

func igCaptionUntrustedSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"untrusted": map[string]any{"type": "boolean"},
			"source":    map[string]any{"type": "string"},
			"notice":    map[string]any{"type": "string"},
			"text":      map[string]any{"type": "string"},
		},
		"required":             []string{"untrusted", "source", "notice"},
		"additionalProperties": false,
	}
}

func igMediaItemSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id":                 map[string]any{"type": "string"},
			"media_type":         map[string]any{"type": "string"},
			"media_product_type": map[string]any{"type": "string"},
			"caption":            igCaptionUntrustedSchema(),
			"permalink":          map[string]any{"type": "string"},
			"timestamp":          map[string]any{"type": "string"},
			"media_url":          map[string]any{"type": "string"},
			"thumbnail_url":      map[string]any{"type": "string"},
			"children_count":     map[string]any{"type": "integer"},
		},
		"required":             []string{"id", "media_type"},
		"additionalProperties": false,
	}
}

func igGetQuotaEntry() Entry {
	return Entry{
		Name:    "ig_get_quota",
		Toolset: "ig.read",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Fetch the rolling 24-hour Instagram content publishing quota for an Instagram professional account.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account": map[string]any{"type": "string"},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"bucket":         map[string]any{"type": "string"},
				"limit":          map[string]any{"type": "integer"},
				"window_seconds": map[string]any{"type": "integer"},
				"used":           map[string]any{"type": "integer"},
				"reserved":       map[string]any{"type": "integer"},
				"remaining":      map[string]any{"type": "integer"},
				"resets_at":      map[string]any{"type": []string{"string", "null"}},
				"source":         map[string]any{"type": "string", "enum": []string{"api", "snapshot"}},
				"fetched_at":     map[string]any{"type": "string"},
			},
			"required": []string{
				"bucket",
				"limit",
				"window_seconds",
				"used",
				"reserved",
				"remaining",
				"resets_at",
				"source",
				"fetched_at",
			},
			"additionalProperties": false,
		},
	}
}

func igListMediaEntry() Entry {
	return Entry{
		Name:    "ig_list_media",
		Toolset: "ig.read",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "List published Instagram media items for a professional account with opaque cursor pagination. Captions are wrapped as untrusted content.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account": map[string]any{"type": "string"},
				"limit":   map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
				"cursor":  map[string]any{"type": "string"},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"items":       map[string]any{"type": "array", "items": igMediaItemSchema()},
				"next_cursor": map[string]any{"type": "string"},
			},
			"required":             []string{"items"},
			"additionalProperties": false,
		},
	}
}

func igMeEntry() Entry {
	return Entry{
		Name:    "ig_me",
		Toolset: "ig.read",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Fetch the authenticated Instagram professional account profile (id, username, name, account_type, followers_count, media_count, auth_profile).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account": map[string]any{"type": "string"},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":              map[string]any{"type": "string"},
				"username":        map[string]any{"type": "string"},
				"name":            map[string]any{"type": "string"},
				"account_type":    map[string]any{"type": "string"},
				"followers_count": map[string]any{"type": "integer"},
				"media_count":     map[string]any{"type": "integer"},
				"auth_profile":    map[string]any{"type": "string"},
			},
			"required":             []string{"id", "username", "account_type", "followers_count", "media_count", "auth_profile"},
			"additionalProperties": false,
		},
	}
}

func igPublishEntry() Entry {
	return Entry{
		Name:    "ig_publish",
		Toolset: "ig.write",
		Class:   ClassWrite,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Prepare and publish an Instagram image, video, reel, story, or carousel after human confirmation.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":  map[string]any{"type": "string"},
				"kind":     map[string]any{"type": "string", "enum": []string{"image", "video", "reels", "stories", "carousel"}},
				"caption":  map[string]any{"type": "string"},
				"alt_text": map[string]any{"type": "string"},
				"media": map[string]any{
					"type":     "array",
					"minItems": 1,
					"maxItems": 20,
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"url":             map[string]any{"type": "string"},
							"staged_media_id": map[string]any{"type": "string"},
							"kind":            map[string]any{"type": "string", "enum": []string{"image", "video"}},
						},
						"additionalProperties": false,
					},
				},
				"share_to_feed":  map[string]any{"type": "boolean"},
				"cover_media_id": map[string]any{"type": "string"},
			},
			"required":             []string{"kind", "media"},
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
				"media_id":        map[string]any{"type": "string"},
				"permalink":       map[string]any{"type": "string"},
				"approval_url":    map[string]any{"type": "string"},
				"expires_at":      map[string]any{"type": "string"},
			},
			"required":             []string{"op_id", "phase"},
			"additionalProperties": false,
		},
	}
}

func igCommentTextUntrustedSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"untrusted": map[string]any{"type": "boolean"},
			"source":    map[string]any{"type": "string"},
			"notice":    map[string]any{"type": "string"},
			"text":      map[string]any{"type": "string"},
		},
		"required":             []string{"untrusted", "source", "notice", "text"},
		"additionalProperties": false,
	}
}

func igCommentItemSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id":          map[string]any{"type": "string"},
			"text":        igCommentTextUntrustedSchema(),
			"username":    igCommentTextUntrustedSchema(),
			"timestamp":   map[string]any{"type": "string"},
			"like_count":  map[string]any{"type": "integer"},
			"hidden":      map[string]any{"type": "boolean"},
			"reply_count": map[string]any{"type": "integer"},
		},
		"required":             []string{"id", "text", "username", "timestamp", "like_count", "hidden", "reply_count"},
		"additionalProperties": false,
	}
}

func igListCommentsEntry() Entry {
	return Entry{
		Name:    "ig_list_comments",
		Toolset: "ig.read",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "List comments under an Instagram media item with opaque cursor pagination. Comment text and usernames are wrapped as untrusted content.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":        map[string]any{"type": "string"},
				"media_id":       map[string]any{"type": "string", "minLength": 1},
				"cursor":         map[string]any{"type": "string"},
				"limit":          map[string]any{"type": "integer", "minimum": 1, "maximum": 50},
				"include_hidden": map[string]any{"type": "boolean"},
			},
			"required":             []string{"media_id"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"comments":    map[string]any{"type": "array", "items": igCommentItemSchema()},
				"next_cursor": map[string]any{"type": "string"},
			},
			"required":             []string{"comments"},
			"additionalProperties": false,
		},
	}
}

func igReplyCommentEntry() Entry {
	return Entry{
		Name:    "ig_reply_comment",
		Toolset: "ig.write",
		Class:   ClassWrite,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Reply to a top-level Instagram comment after confirmation.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":    map[string]any{"type": "string"},
				"comment_id": map[string]any{"type": "string", "minLength": 1},
				"text":       map[string]any{"type": "string", "minLength": 1, "maxLength": 2200},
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
				"comment_id":      map[string]any{"type": "string"},
				"approval_url":    map[string]any{"type": "string"},
				"expires_at":      map[string]any{"type": "string"},
			},
			"required":             []string{"op_id", "phase"},
			"additionalProperties": false,
		},
	}
}

func igHideCommentEntry() Entry {
	return Entry{
		Name:    "ig_hide_comment",
		Toolset: "ig.moderation",
		Class:   ClassWrite,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   true,
		},
		Description: "Hide or unhide an Instagram comment after confirmation.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":    map[string]any{"type": "string"},
				"comment_id": map[string]any{"type": "string", "minLength": 1},
				"hide":       map[string]any{"type": "boolean"},
			},
			"required":             []string{"comment_id", "hide"},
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
				"comment_id":      map[string]any{"type": "string"},
				"hidden":          map[string]any{"type": "boolean"},
				"approval_url":    map[string]any{"type": "string"},
				"expires_at":      map[string]any{"type": "string"},
			},
			"required":             []string{"op_id", "phase"},
			"additionalProperties": false,
		},
	}
}

func igDeleteCommentEntry() Entry {
	return Entry{
		Name:    "ig_delete_comment",
		Toolset: "ig.delete",
		Class:   ClassDestructive,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: true,
			IdempotentHint:  true,
			OpenWorldHint:   true,
		},
		Description: "Permanently delete an Instagram comment after explicit human confirmation (human channels only).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":    map[string]any{"type": "string"},
				"comment_id": map[string]any{"type": "string", "minLength": 1},
			},
			"required":             []string{"comment_id"},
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
				"comment_id":      map[string]any{"type": "string"},
				"already_absent":  map[string]any{"type": "boolean"},
				"approval_url":    map[string]any{"type": "string"},
				"expires_at":      map[string]any{"type": "string"},
			},
			"required":             []string{"op_id", "phase"},
			"additionalProperties": false,
		},
	}
}

func igGetInsightsEntry() Entry {
	return Entry{
		Name:    "ig_get_insights",
		Toolset: "ig.insights",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Fetch Instagram media or account daily insights metrics.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":  map[string]any{"type": "string"},
				"media_id": map[string]any{"type": "string"},
				"metrics": map[string]any{
					"type":  "array",
					"items": map[string]any{"type": "string"},
				},
				"since":       map[string]any{"type": "string"},
				"until":       map[string]any{"type": "string"},
				"metric_type": map[string]any{"type": "string", "enum": []string{"time_series", "total_value"}},
				"breakdown": map[string]any{
					"type": "string",
					"enum": []string{"age", "gender", "country", "city", "media_product_type", "follow_type", "contact_button_type"},
				},
				"timeframe": map[string]any{
					"type": "string",
					"enum": []string{"this_month", "this_week", "last_14_days", "last_30_days", "last_90_days", "prev_month"},
				},
				"period": map[string]any{
					"type": "string",
					"enum": []string{"day", "week", "days_28", "month", "lifetime"},
				},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"scope": map[string]any{"type": "string", "enum": []string{"media", "account"}},
				"values": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"metric": map[string]any{"type": "string"},
							"period": map[string]any{"type": "string"},
							"value":  map[string]any{"type": "integer"},
							"series": map[string]any{
								"type": "array",
								"items": map[string]any{
									"type": "object",
									"properties": map[string]any{
										"date":  map[string]any{"type": "string"},
										"value": map[string]any{"type": "integer"},
									},
									"required":             []string{"date", "value"},
									"additionalProperties": false,
								},
							},
							"breakdown_values": map[string]any{
								"type":                 "object",
								"additionalProperties": map[string]any{"type": "integer"},
							},
						},
						"required":             []string{"metric"},
						"additionalProperties": false,
					},
				},
				"warnings": map[string]any{
					"type":  "array",
					"items": map[string]any{"type": "string"},
				},
			},
			"required":             []string{"scope", "values"},
			"additionalProperties": false,
		},
	}
}
