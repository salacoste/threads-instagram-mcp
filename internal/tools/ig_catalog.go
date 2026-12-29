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

func igHashtagBudgetSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"used":      map[string]any{"type": "integer"},
			"limit":     map[string]any{"type": "integer"},
			"remaining": map[string]any{"type": "integer"},
			"resets_at": map[string]any{"type": "string"},
		},
		"required":             []string{"used", "limit", "remaining"},
		"additionalProperties": false,
	}
}

func igUserTagSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"username": map[string]any{"type": "string", "minLength": 1},
			"x":        map[string]any{"type": "number", "minimum": 0, "maximum": 1},
			"y":        map[string]any{"type": "number", "minimum": 0, "maximum": 1},
		},
		"required":             []string{"username", "x", "y"},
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
				"hashtag_budget": igHashtagBudgetSchema(),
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
				"format":  map[string]any{"type": "string", "enum": []string{"json", "compact"}},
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
		Description: "Prepare and publish or schedule an Instagram image, video, reel, story, or carousel after human confirmation.",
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
							"path":            map[string]any{"type": "string"},
							"staged_media_id": map[string]any{"type": "string"},
							"kind":            map[string]any{"type": "string", "enum": []string{"image", "video"}},
							"alt_text":        map[string]any{"type": "string"},
							"user_tags": map[string]any{
								"type":     "array",
								"maxItems": 20,
								"items":    igUserTagSchema(),
							},
						},
						"additionalProperties": false,
					},
				},
				"share_to_feed":  map[string]any{"type": "boolean"},
				"cover_media_id": map[string]any{"type": "string"},
				"trial_params": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"graduation_strategy": map[string]any{"type": "string", "enum": []string{"MANUAL", "SS_PERFORMANCE"}},
					},
					"required":             []string{"graduation_strategy"},
					"additionalProperties": false,
				},
				"collaborators": map[string]any{
					"type":     "array",
					"maxItems": 3,
					"items":    map[string]any{"type": "string"},
				},
				"user_tags": map[string]any{
					"type":     "array",
					"maxItems": 20,
					"items":    igUserTagSchema(),
				},
				"location_id":         map[string]any{"type": "string"},
				"thumb_offset":        map[string]any{"type": "integer", "minimum": 0},
				"is_ai_generated":     map[string]any{"type": "boolean"},
				"is_paid_partnership": map[string]any{"type": "boolean"},
				"branded_content_sponsor_ids": map[string]any{
					"type":     "array",
					"maxItems": 2,
					"items":    map[string]any{"type": "string"},
				},
				"audio_configuration": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"audio_id":     map[string]any{"type": "string", "minLength": 1},
						"audio_volume": map[string]any{"type": "integer", "minimum": 0, "maximum": 100},
						"video_volume": map[string]any{"type": "integer", "minimum": 0, "maximum": 100},
					},
					"required":             []string{"audio_id"},
					"additionalProperties": false,
				},
				"first_comment": map[string]any{"type": "string", "minLength": 1, "maxLength": MaxIGFirstCommentLen},
				"schedule_at":   map[string]any{"type": "string", "format": "date-time"},
				"dry_run":       map[string]any{"type": "boolean"},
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
				"media_id":            map[string]any{"type": "string"},
				"permalink":           map[string]any{"type": "string"},
				"first_comment_id":    map[string]any{"type": "string"},
				"first_comment_error": map[string]any{"type": "string"},
				"approval_url":        map[string]any{"type": "string"},
				"expires_at":      map[string]any{"type": "string"},
				"scheduled_at":    map[string]any{"type": "string"},
				"job_id":          map[string]any{"type": "string"},
				"preview_text":    map[string]any{"type": "string"},
				"payload_digest":  map[string]any{"type": "string"},
				"planned_calls": map[string]any{
					"type":  "array",
					"items": map[string]any{"type": "string"},
				},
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
				"format":         map[string]any{"type": "string", "enum": []string{"json", "compact"}},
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
				"dry_run":    map[string]any{"type": "boolean"},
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
				"dry_run":    map[string]any{"type": "boolean"},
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

func igBusinessDiscoveryEntry() Entry {
	return Entry{
		Name:    "ig_business_discovery",
		Toolset: "ig.read",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Look up a public Instagram Business or Creator account profile and recent media via Business Discovery (requires Facebook Login or Unified auth profile). All third-party free text is wrapped as untrusted content.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":     map[string]any{"type": "string"},
				"username":    map[string]any{"type": "string", "minLength": 1},
				"media_limit": map[string]any{"type": "integer", "minimum": 0, "maximum": 50},
				"cursor":      map[string]any{"type": "string"},
			},
			"required":             []string{"username"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":                  map[string]any{"type": "string"},
				"followers_count":     map[string]any{"type": "integer"},
				"follows_count":       map[string]any{"type": "integer"},
				"media_count":         map[string]any{"type": "integer"},
				"profile_picture_url": map[string]any{"type": "string"},
				"untrusted": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"untrusted": map[string]any{"type": "boolean"},
						"source":    map[string]any{"type": "string"},
						"notice":    map[string]any{"type": "string"},
						"username":  map[string]any{"type": "string"},
						"name":      map[string]any{"type": "string"},
						"biography": map[string]any{"type": "string"},
						"website":   map[string]any{"type": "string"},
					},
					"required":             []string{"untrusted", "source", "notice"},
					"additionalProperties": false,
				},
				"media": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"id":                 map[string]any{"type": "string"},
							"media_type":         map[string]any{"type": "string"},
							"media_product_type": map[string]any{"type": "string"},
							"caption":            igCaptionUntrustedSchema(),
							"permalink":          map[string]any{"type": "string"},
							"timestamp":          map[string]any{"type": "string"},
							"like_count":         map[string]any{"type": "integer"},
							"comments_count":     map[string]any{"type": "integer"},
						},
						"required":             []string{"id", "media_type"},
						"additionalProperties": false,
					},
				},
				"next_cursor":   map[string]any{"type": "string"},
				"fallback_used": map[string]any{"type": "boolean"},
			},
			"required":             []string{"followers_count", "media_count", "untrusted", "media"},
			"additionalProperties": false,
		},
	}
}

func igGetMediaEntry() Entry {
	return Entry{
		Name:    "ig_get_media",
		Toolset: "ig.read",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Fetch detailed metadata for a single Instagram media object by ID, with automatic Story-field fallback. Captions are wrapped as untrusted content.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":  map[string]any{"type": "string"},
				"media_id": map[string]any{"type": "string", "minLength": 1},
			},
			"required":             []string{"media_id"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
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
				"like_count":         map[string]any{"type": "integer"},
				"comments_count":     map[string]any{"type": "integer"},
				"children": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"id":            map[string]any{"type": "string"},
							"media_type":    map[string]any{"type": "string"},
							"media_url":     map[string]any{"type": "string"},
							"thumbnail_url": map[string]any{"type": "string"},
						},
						"required":             []string{"id"},
						"additionalProperties": false,
					},
				},
				"fallback_used": map[string]any{"type": "boolean"},
			},
			"required":             []string{"id", "media_type"},
			"additionalProperties": false,
		},
	}
}

func igSearchHashtagEntry() Entry {
	return Entry{
		Name:    "ig_search_hashtag",
		Toolset: "ig.read",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Resolve an Instagram hashtag name to its hashtag ID under Meta's rolling 30 unique hashtags per 7 days budget (requires Facebook Login or Unified auth profile).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account": map[string]any{"type": "string"},
				"q":       map[string]any{"type": "string", "minLength": 1},
			},
			"required":             []string{"q"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"hashtag_id":     map[string]any{"type": "string"},
				"normalized_tag": map[string]any{"type": "string"},
				"cached":         map[string]any{"type": "boolean"},
				"hashtag_budget": igHashtagBudgetSchema(),
			},
			"required":             []string{"hashtag_id", "normalized_tag", "cached"},
			"additionalProperties": false,
		},
	}
}

func igGetHashtagMediaEntry() Entry {
	return Entry{
		Name:    "ig_get_hashtag_media",
		Toolset: "ig.read",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Fetch top or recent public Instagram media for a resolved hashtag ID (requires Facebook Login or Unified auth profile). Captions are wrapped as untrusted content.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":    map[string]any{"type": "string"},
				"hashtag_id": map[string]any{"type": "string", "minLength": 1},
				"kind":       map[string]any{"type": "string", "enum": []string{"top", "recent"}},
				"edge":       map[string]any{"type": "string", "enum": []string{"top", "recent"}},
				"limit":      map[string]any{"type": "integer", "minimum": 1, "maximum": 50},
				"cursor":     map[string]any{"type": "string"},
			},
			"required":             []string{"hashtag_id"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"hashtag_id": map[string]any{"type": "string"},
				"kind":       map[string]any{"type": "string", "enum": []string{"top", "recent"}},
				"items": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"id":                 map[string]any{"type": "string"},
							"media_type":         map[string]any{"type": "string"},
							"media_product_type": map[string]any{"type": "string"},
							"caption":            igCaptionUntrustedSchema(),
							"permalink":          map[string]any{"type": "string"},
							"timestamp":          map[string]any{"type": "string"},
							"media_url":          map[string]any{"type": "string"},
							"like_count":         map[string]any{"type": "integer"},
							"comments_count":     map[string]any{"type": "integer"},
							"children_count":     map[string]any{"type": "integer"},
						},
						"required":             []string{"id", "media_type"},
						"additionalProperties": false,
					},
				},
				"next_cursor": map[string]any{"type": "string"},
			},
			"required":             []string{"hashtag_id", "kind", "items"},
			"additionalProperties": false,
		},
	}
}

func igMentionUntrustedSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"untrusted": map[string]any{"type": "boolean"},
			"source":    map[string]any{"type": "string"},
			"notice":    map[string]any{"type": "string"},
			"username":  map[string]any{"type": "string"},
			"caption":   map[string]any{"type": "string"},
			"text":      map[string]any{"type": "string"},
		},
		"required":             []string{"untrusted", "source", "notice"},
		"additionalProperties": false,
	}
}

func igMentionMediaViewSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id":                 map[string]any{"type": "string"},
			"media_type":         map[string]any{"type": "string"},
			"media_product_type": map[string]any{"type": "string"},
			"permalink":          map[string]any{"type": "string"},
			"timestamp":          map[string]any{"type": "string"},
			"media_url":          map[string]any{"type": "string"},
			"like_count":         map[string]any{"type": "integer"},
			"comments_count":     map[string]any{"type": "integer"},
			"untrusted":          igMentionUntrustedSchema(),
		},
		"required":             []string{"id", "untrusted"},
		"additionalProperties": false,
	}
}

func igListMentionsEntry() Entry {
	return Entry{
		Name:    "ig_list_mentions",
		Toolset: "ig.read",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "List Instagram media where the account is tagged (mode=tags), or fetch a specific mentioned media or comment. All third-party free text is wrapped as untrusted content.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":    map[string]any{"type": "string"},
				"mode":       map[string]any{"type": "string", "enum": []string{"tags", "mentioned_media", "mentioned_comment"}},
				"media_id":   map[string]any{"type": "string"},
				"comment_id": map[string]any{"type": "string"},
				"media_type": map[string]any{"type": "string", "enum": []string{"IMAGE", "VIDEO", "CAROUSEL_ALBUM"}},
				"since":      map[string]any{"type": "string"},
				"until":      map[string]any{"type": "string"},
				"limit":      map[string]any{"type": "integer", "minimum": 1, "maximum": 50},
				"cursor":     map[string]any{"type": "string"},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"mode":            map[string]any{"type": "string", "enum": []string{"tags", "mentioned_media", "mentioned_comment"}},
				"items":           map[string]any{"type": "array", "items": igMentionMediaViewSchema()},
				"mentioned_media": igMentionMediaViewSchema(),
				"mentioned_comment": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":         map[string]any{"type": "string"},
						"timestamp":  map[string]any{"type": "string"},
						"like_count": map[string]any{"type": "integer"},
						"media":      igMentionMediaViewSchema(),
						"untrusted":  igMentionUntrustedSchema(),
					},
					"required":             []string{"id", "untrusted"},
					"additionalProperties": false,
				},
				"next_cursor": map[string]any{"type": "string"},
			},
			"required":             []string{"mode"},
			"additionalProperties": false,
		},
	}
}

func igToggleCommentsEntry() Entry {
	return Entry{
		Name:    "ig_toggle_comments",
		Toolset: "ig.moderation",
		Class:   ClassWrite,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   true,
		},
		Description: "Enable or disable comments on an Instagram media item after human confirmation.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":         map[string]any{"type": "string"},
				"media_id":        map[string]any{"type": "string", "minLength": 1},
				"comment_enabled": map[string]any{"type": "boolean"},
				"dry_run":         map[string]any{"type": "boolean"},
			},
			"required":             []string{"media_id", "comment_enabled"},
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
				"comment_enabled": map[string]any{"type": "boolean"},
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

func igDeleteMediaEntry() Entry {
	return Entry{
		Name:    "ig_delete_media",
		Toolset: "ig.delete",
		Class:   ClassDestructive,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: true,
			IdempotentHint:  true,
			OpenWorldHint:   true,
		},
		Description: "Permanently delete an Instagram media item after explicit human confirmation (human channels only).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":  map[string]any{"type": "string"},
				"media_id": map[string]any{"type": "string", "minLength": 1},
				"dry_run":  map[string]any{"type": "boolean"},
			},
			"required":             []string{"media_id"},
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
				"deleted":         map[string]any{"type": "boolean"},
				"already_absent":  map[string]any{"type": "boolean"},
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

func igListCollabInvitesEntry() Entry {
	return Entry{
		Name:    "ig_list_collab_invites",
		Toolset: "ig.read",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "List pending Instagram collaboration invites for an account with cursor pagination. Owner usernames and captions are wrapped as untrusted content.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account": map[string]any{"type": "string"},
				"limit":   map[string]any{"type": "integer", "minimum": 1, "maximum": 50},
				"cursor":  map[string]any{"type": "string"},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"invites": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"media_id":             map[string]any{"type": "string"},
							"media_owner_username": igCommentTextUntrustedSchema(),
							"caption":              igCommentTextUntrustedSchema(),
							"media_url":            map[string]any{"type": "string"},
						},
						"required":             []string{"media_id"},
						"additionalProperties": false,
					},
				},
				"next_cursor": map[string]any{"type": "string"},
			},
			"required":             []string{"invites"},
			"additionalProperties": false,
		},
	}
}

func igRespondCollabInviteEntry() Entry {
	return Entry{
		Name:    "ig_respond_collab_invite",
		Toolset: "ig.write",
		Class:   ClassWrite,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Accept or decline a pending Instagram collaboration invite after human confirmation.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":  map[string]any{"type": "string"},
				"media_id": map[string]any{"type": "string", "minLength": 1},
				"accept":   map[string]any{"type": "boolean"},
				"dry_run":  map[string]any{"type": "boolean"},
			},
			"required":             []string{"media_id", "accept"},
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
				"accept":          map[string]any{"type": "boolean"},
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

func igSearchAudioEntry() Entry {
	return Entry{
		Name:    "ig_search_audio",
		Toolset: "ig.read",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Search or browse trending Instagram Reels audio tracks (music or original_sound; requires Facebook Login or Unified auth profile). Track titles and artist names are wrapped as untrusted content.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":      map[string]any{"type": "string"},
				"audio_type":   map[string]any{"type": "string", "enum": []string{"music", "original_sound"}},
				"search_query": map[string]any{"type": "string"},
				"limit":        map[string]any{"type": "integer", "minimum": 1, "maximum": MaxIGAudioSearchLimit},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"audio_type":   map[string]any{"type": "string", "enum": []string{"music", "original_sound"}},
				"search_query": map[string]any{"type": "string"},
				"tracks": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"id":          map[string]any{"type": "string"},
							"audio_type":  map[string]any{"type": "string"},
							"duration_ms": map[string]any{"type": "integer"},
							"is_trending": map[string]any{"type": "boolean"},
							"explicit":    map[string]any{"type": "boolean"},
							"preview_url": map[string]any{"type": "string"},
							"untrusted": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"untrusted":   map[string]any{"type": "boolean"},
									"source":      map[string]any{"type": "string"},
									"notice":      map[string]any{"type": "string"},
									"title":       map[string]any{"type": "string"},
									"artist_name": map[string]any{"type": "string"},
								},
								"required":             []string{"untrusted", "source", "notice"},
								"additionalProperties": false,
							},
						},
						"required":             []string{"id", "untrusted"},
						"additionalProperties": false,
					},
				},
				"next_cursor": map[string]any{"type": "string"},
			},
			"required":             []string{"audio_type", "tracks"},
			"additionalProperties": false,
		},
	}
}
