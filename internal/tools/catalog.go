// Package tools holds the tool catalog as data (architecture section 7.1): name, toolset,
// safety class, MCP annotations and schemas. It must not import the MCP SDK (architecture
// section 5, rule 2).
package tools

import "sort"

// Class is the safety class of a tool (architecture section 7.1).
type Class string

const (
	// ClassRead only reads Meta or local data.
	ClassRead Class = "read"
	// ClassLocal changes only local state (media staging, default account).
	ClassLocal Class = "local"
	// ClassWrite is a public, reversible action that needs confirmation.
	ClassWrite Class = "write"
	// ClassDestructive is an irreversible action that only a human may confirm.
	ClassDestructive Class = "destructive"
)

// Annotations are the MCP tool annotation hints, as plain booleans.
type Annotations struct {
	ReadOnlyHint    bool
	DestructiveHint bool
	IdempotentHint  bool
	OpenWorldHint   bool
}

// Entry is one tool definition. Registry entries carry no schemas; Catalog entries
// carry both input and output JSON schemas.
type Entry struct {
	Name         string
	Toolset      string
	Class        Class
	Annotations  Annotations
	Description  string
	InputSchema  map[string]any
	OutputSchema map[string]any
}

// Catalog returns the tools that have a handler in the current wave, with schemas.
// Every entry matches its Registry entry in canonical lexicographical order.
func Catalog() []Entry {
	out := []Entry{
		accountsConnectEntry(),
		accountsDisconnectEntry(),
		accountsListEntry(),
		accountsSetDefaultEntry(),
		auditQueryEntry(),
		igBusinessDiscoveryEntry(),
		igDeleteCommentEntry(),
		igDeleteMediaEntry(),
		igGetHashtagMediaEntry(),
		igGetInsightsEntry(),
		igGetMediaEntry(),
		igGetQuotaEntry(),
		igHideCommentEntry(),
		igListCollabInvitesEntry(),
		igListCommentsEntry(),
		igListMediaEntry(),
		igListMentionsEntry(),
		igMeEntry(),
		igPublishEntry(),
		igReplyCommentEntry(),
		igRespondCollabInviteEntry(),
		igSearchAudioEntry(),
		igSearchHashtagEntry(),
		igToggleCommentsEntry(),
		inboxListEntry(),
		inboxMarkHandledEntry(),
		mediaListEntry(),
		mediaReleaseEntry(),
		mediaStageEntry(),
		operationCancelEntry(),
		operationConfirmEntry(),
		operationGetEntry(),
		operationsListEntry(),
		serverDiagnosticsEntry(),
		threadsDeletePostEntry(),
		threadsGetInsightsEntry(),
		threadsGetPostEntry(),
		threadsGetQuotaEntry(),
		threadsHideReplyEntry(),
		threadsListMentionsEntry(),
		threadsListPendingRepliesEntry(),
		threadsListPostsEntry(),
		threadsListRepliesEntry(),
		threadsLookupProfileEntry(),
		threadsMeEntry(),
		threadsPostEntry(),
		threadsPostChainEntry(),
		threadsReplyEntry(),
		threadsRepostEntry(),
		threadsReviewPendingReplyEntry(),
		threadsSearchEntry(),
		threadsSearchLocationsEntry(),
		threadsUnhideReplyEntry(),
	}
	out = append(out, DraftsCatalog()...)
	out = append(out, AnalyticsCatalog()...)
	out = append(out, BatchCatalog()...)
	out = append(out, MediaPrepCatalog()...)
	out = append(out, IntelCatalog()...)
	out = append(out, IntelV15Tools()...)
	out = append(out, IGStoriesTools()...)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func diagProblemSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"code":    map[string]any{"type": "string"},
			"message": map[string]any{"type": "string"},
			"hint":    map[string]any{"type": "string"},
		},
		"required":             []string{"code", "message", "hint"},
		"additionalProperties": false,
	}
}

func diagWarningSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"code":    map[string]any{"type": "string"},
			"account": map[string]any{"type": "string"},
			"message": map[string]any{"type": "string"},
			"hint":    map[string]any{"type": "string"},
			"details": map[string]any{"type": "object"},
		},
		"required":             []string{"code", "message", "hint"},
		"additionalProperties": false,
	}
}

func accountItemSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"account_id":       map[string]any{"type": "string"},
			"handle":           map[string]any{"type": "string"},
			"platform":         map[string]any{"type": "string"},
			"auth_profile":     map[string]any{"type": "string"},
			"status":           map[string]any{"type": "string"},
			"is_default":       map[string]any{"type": "boolean"},
			"token_expires_at": map[string]any{"type": "string"},
			"grant_expires_at": map[string]any{"type": "string"},
			"missing_scopes":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"warnings":         map[string]any{"type": "array", "items": diagWarningSchema()},
		},
		"required":             []string{"account_id", "handle", "platform", "auth_profile", "status", "is_default", "missing_scopes", "warnings"},
		"additionalProperties": false,
	}
}

func idRefSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id": map[string]any{"type": "string"},
		},
		"required":             []string{"id"},
		"additionalProperties": false,
	}
}

func postUntrustedSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"untrusted": map[string]any{"type": "boolean"},
			"source":    map[string]any{"type": "string"},
			"notice":    map[string]any{"type": "string"},
			"text":      map[string]any{"type": "string"},
			"username":  map[string]any{"type": "string"},
			"alt_text":  map[string]any{"type": "string"},
			"topic_tag": map[string]any{"type": "string"},
		},
		"required":             []string{"untrusted", "source", "notice"},
		"additionalProperties": false,
	}
}

func postItemSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id":                  map[string]any{"type": "string"},
			"media_product_type":  map[string]any{"type": "string"},
			"media_type":          map[string]any{"type": "string"},
			"media_url":           map[string]any{"type": "string"},
			"permalink":           map[string]any{"type": "string"},
			"owner":               idRefSchema(),
			"timestamp":           map[string]any{"type": "string"},
			"shortcode":           map[string]any{"type": "string"},
			"thumbnail_url":       map[string]any{"type": "string"},
			"children":            map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"is_quote_post":       map[string]any{"type": "boolean"},
			"quoted_post":         idRefSchema(),
			"reposted_post":       idRefSchema(),
			"link_attachment_url": map[string]any{"type": "string"},
			"has_replies":         map[string]any{"type": "boolean"},
			"reply_audience":      map[string]any{"type": "string"},
			"is_reply":            map[string]any{"type": "boolean"},
			"hide_status":         map[string]any{"type": "string"},
			"root_post_id":        map[string]any{"type": "string"},
			"replied_to_id":       map[string]any{"type": "string"},
			"untrusted":           postUntrustedSchema(),
		},
		"required":             []string{"id", "untrusted"},
		"additionalProperties": false,
	}
}

func replyUntrustedSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"untrusted": map[string]any{"type": "boolean"},
			"source":    map[string]any{"type": "string"},
			"notice":    map[string]any{"type": "string"},
			"text":      map[string]any{"type": "string"},
			"username":  map[string]any{"type": "string"},
			"topic_tag": map[string]any{"type": "string"},
		},
		"required":             []string{"untrusted", "source", "notice"},
		"additionalProperties": false,
	}
}

func replyItemSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id":                 map[string]any{"type": "string"},
			"timestamp":          map[string]any{"type": "string"},
			"root_post_id":       map[string]any{"type": "string"},
			"replied_to_id":      map[string]any{"type": "string"},
			"hide_status":        map[string]any{"type": "string"},
			"has_replies":        map[string]any{"type": "boolean"},
			"permalink":          map[string]any{"type": "string"},
			"media_type":         map[string]any{"type": "string"},
			"media_product_type": map[string]any{"type": "string"},
			"shortcode":          map[string]any{"type": "string"},
			"is_reply":           map[string]any{"type": "boolean"},
			"untrusted":          replyUntrustedSchema(),
		},
		"required":             []string{"id", "untrusted"},
		"additionalProperties": false,
	}
}

func opEventSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"at":     map[string]any{"type": "string"},
			"from":   map[string]any{"type": "string"},
			"to":     map[string]any{"type": "string"},
			"actor":  map[string]any{"type": "string"},
			"detail": map[string]any{"type": "object"},
		},
		"required":             []string{"at", "from", "to", "actor"},
		"additionalProperties": false,
	}
}

func opSummarySchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"op_id":           map[string]any{"type": "string"},
			"kind":            map[string]any{"type": "string"},
			"account":         map[string]any{"type": "string"},
			"phase":           map[string]any{"type": "string"},
			"confirm_channel": map[string]any{"type": "string"},
			"preview_text":    map[string]any{"type": "string"},
			"expires_at":      map[string]any{"type": "string"},
			"created_at":      map[string]any{"type": "string"},
			"updated_at":      map[string]any{"type": "string"},
			"media_id":        map[string]any{"type": "string"},
			"permalink":       map[string]any{"type": "string"},
		},
		"required":             []string{"op_id", "kind", "account", "phase", "preview_text", "created_at", "updated_at"},
		"additionalProperties": false,
	}
}

func accountsConnectEntry() Entry {
	return Entry{
		Name:    "accounts_connect",
		Toolset: "accounts",
		Class:   ClassLocal,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Start a Meta Threads OAuth connection flow and return the authorization URL for the human to approve.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"toolsets": map[string]any{
					"type":  "array",
					"items": map[string]any{"type": "string"},
				},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"authorize_url": map[string]any{"type": "string"},
				"expires_at":    map[string]any{"type": "string"},
				"scopes":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			},
			"required":             []string{"authorize_url", "expires_at", "scopes"},
			"additionalProperties": false,
		},
	}
}

func accountsDisconnectEntry() Entry {
	return Entry{
		Name:    "accounts_disconnect",
		Toolset: "accounts",
		Class:   ClassDestructive,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: true,
			IdempotentHint:  true,
			OpenWorldHint:   false,
		},
		Description: "Disconnect a Threads account and purge its stored tokens and cached data after explicit human confirmation.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account": map[string]any{"type": "string", "minLength": 1},
			},
			"required":             []string{"account"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"op_id":        map[string]any{"type": "string"},
				"phase":        map[string]any{"type": "string"},
				"account_id":   map[string]any{"type": "string"},
				"handle":       map[string]any{"type": "string"},
				"status":       map[string]any{"type": "string"},
				"reason":       map[string]any{"type": "string"},
				"channel":      map[string]any{"type": "string"},
				"approval_url": map[string]any{"type": "string"},
				"expires_at":   map[string]any{"type": "string"},
			},
			"required":             []string{"op_id", "phase"},
			"additionalProperties": false,
		},
	}
}

func accountsListEntry() Entry {
	return Entry{
		Name:    "accounts_list",
		Toolset: "accounts",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   false,
		},
		Description: "List connected Meta Threads accounts for the current principal, including status, missing scopes, and health warnings.",
		InputSchema: map[string]any{
			"type":                 "object",
			"properties":           map[string]any{},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"items": map[string]any{
					"type":  "array",
					"items": accountItemSchema(),
				},
			},
			"required":             []string{"items"},
			"additionalProperties": false,
		},
	}
}

func accountsSetDefaultEntry() Entry {
	return Entry{
		Name:    "accounts_set_default",
		Toolset: "accounts",
		Class:   ClassLocal,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   false,
		},
		Description: "Set one connected account as the default account for the current principal.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account": map[string]any{"type": "string", "minLength": 1},
			},
			"required":             []string{"account"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account_id": map[string]any{"type": "string"},
				"handle":     map[string]any{"type": "string"},
				"platform":   map[string]any{"type": "string"},
				"is_default": map[string]any{"type": "boolean"},
			},
			"required":             []string{"account_id", "handle", "platform", "is_default"},
			"additionalProperties": false,
		},
	}
}

func operationCancelEntry() Entry {
	return Entry{
		Name:    "operation_cancel",
		Toolset: "ops",
		Class:   ClassLocal,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   false,
		},
		Description: "Cancel a prepared, approved, or scheduled operation before it publishes.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"op_id":  map[string]any{"type": "string", "minLength": 1},
				"reason": map[string]any{"type": "string"},
			},
			"required":             []string{"op_id"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"op_id":        map[string]any{"type": "string"},
				"kind":         map[string]any{"type": "string"},
				"account":      map[string]any{"type": "string"},
				"phase":        map[string]any{"type": "string"},
				"preview_text": map[string]any{"type": "string"},
			},
			"required":             []string{"op_id", "kind", "account", "phase", "preview_text"},
			"additionalProperties": false,
		},
	}
}

func operationConfirmEntry() Entry {
	return Entry{
		Name:    "operation_confirm",
		Toolset: "ops",
		Class:   ClassWrite,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Approve a prepared write operation using a single-use local confirmation code shown on the server console.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"op_id": map[string]any{"type": "string", "minLength": 1},
				"code":  map[string]any{"type": "string", "minLength": 1},
			},
			"required":             []string{"op_id", "code"},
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
				"scheduled_at":    map[string]any{"type": "string"},
				"job_id":          map[string]any{"type": "string"},
				"links":           map[string]any{"type": "array", "items": chainLinkOutputSchema()},
				"error":           map[string]any{"type": []string{"object", "null"}},
			},
			"required":             []string{"op_id", "kind", "account", "phase", "confirm_channel"},
			"additionalProperties": false,
		},
	}
}

func operationGetEntry() Entry {
	return Entry{
		Name:    "operation_get",
		Toolset: "ops",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   false,
		},
		Description: "Return the current phase, metadata, and chronological lifecycle events of one operation.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"op_id": map[string]any{"type": "string", "minLength": 1},
			},
			"required":             []string{"op_id"},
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
				"preview_text":    map[string]any{"type": "string"},
				"expires_at":      map[string]any{"type": "string"},
				"scheduled_at":    map[string]any{"type": "string"},
				"created_at":      map[string]any{"type": "string"},
				"updated_at":      map[string]any{"type": "string"},
				"media_id":        map[string]any{"type": "string"},
				"permalink":       map[string]any{"type": "string"},
				"job": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":     map[string]any{"type": "string"},
						"state":  map[string]any{"type": "string"},
						"run_at": map[string]any{"type": "string"},
					},
					"required":             []string{"id", "state", "run_at"},
					"additionalProperties": false,
				},
				"error":  map[string]any{"type": []string{"object", "null"}},
				"events": map[string]any{"type": "array", "items": opEventSchema()},
			},
			"required":             []string{"op_id", "kind", "account", "phase", "preview_text", "created_at", "updated_at", "events"},
			"additionalProperties": false,
		},
	}
}

func operationsListEntry() Entry {
	return Entry{
		Name:    "operations_list",
		Toolset: "ops",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   false,
		},
		Description: "List operations owned by the current principal with optional phase, account, and time-window filters.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"phase": map[string]any{
					"type":  "array",
					"items": map[string]any{"type": "string"},
				},
				"account": map[string]any{"type": "string"},
				"since":   map[string]any{"type": "string"},
				"until":   map[string]any{"type": "string"},
				"limit":   map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
				"cursor":  map[string]any{"type": "string"},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"items": map[string]any{
					"type":  "array",
					"items": opSummarySchema(),
				},
				"next_cursor": map[string]any{"type": "string"},
			},
			"required":             []string{"items"},
			"additionalProperties": false,
		},
	}
}

func serverDiagnosticsEntry() Entry {
	return Entry{
		Name:    "server_diagnostics",
		Toolset: "ops",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   false,
		},
		Description: "Return server version, negotiated protocol era, active toolsets, media backend state, quotas, and configuration problems or warnings.",
		InputSchema: map[string]any{
			"type":                 "object",
			"properties":           map[string]any{},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"version":  map[string]any{"type": "string"},
				"commit":   map[string]any{"type": "string"},
				"era":      map[string]any{"type": "string"},
				"mode":     map[string]any{"type": "string"},
				"toolsets":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"readonly":         map[string]any{"type": "boolean"},
				"dry_run":          map[string]any{"type": "boolean"},
				"disabled_actions": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"media": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"host":       map[string]any{"type": "string"},
						"last_probe": map[string]any{"type": []string{"object", "null"}},
					},
					"required":             []string{"host", "last_probe"},
					"additionalProperties": false,
				},
				"quotas": map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
				"problems": map[string]any{
					"type":  "array",
					"items": diagProblemSchema(),
				},
				"warnings": map[string]any{
					"type":  "array",
					"items": diagWarningSchema(),
				},
				"instagram_accounts": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"account_id":       map[string]any{"type": "string"},
							"handle":           map[string]any{"type": "string"},
							"auth_profile":     map[string]any{"type": "string"},
							"host":             map[string]any{"type": "string"},
							"token_expires_at": map[string]any{"type": []string{"string", "null"}},
							"available_tools":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
							"unavailable_tools": map[string]any{
								"type": "array",
								"items": map[string]any{
									"type": "object",
									"properties": map[string]any{
										"tool":   map[string]any{"type": "string"},
										"reason": map[string]any{"type": "string"},
										"hint":   map[string]any{"type": "string"},
									},
									"required":             []string{"tool", "reason", "hint"},
									"additionalProperties": false,
								},
							},
						},
						"required":             []string{"account_id", "handle", "auth_profile", "host", "token_expires_at", "available_tools", "unavailable_tools"},
						"additionalProperties": false,
					},
				},
				"confirm": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"channels": map[string]any{
							"type": "array",
							"items": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"name":    map[string]any{"type": "string"},
									"warning": map[string]any{"type": "string"},
								},
								"required":             []string{"name", "warning"},
								"additionalProperties": false,
							},
						},
					},
					"required":             []string{"channels"},
					"additionalProperties": false,
				},
				"dm_status": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"enabled":             map[string]any{"type": "boolean"},
						"human_agent_enabled": map[string]any{"type": "boolean"},
						"setup_doc_url":       map[string]any{"type": "string"},
					},
					"required":             []string{"enabled", "human_agent_enabled", "setup_doc_url"},
					"additionalProperties": false,
				},
				"default_account_summary": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"platform":     map[string]any{"type": "string"},
						"handle":       map[string]any{"type": "string"},
						"auth_profile": map[string]any{"type": "string"},
					},
					"required":             []string{"platform", "handle", "auth_profile"},
					"additionalProperties": false,
				},
				"media_capabilities": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"ffmpeg_available":  map[string]any{"type": "boolean"},
						"ffprobe_available": map[string]any{"type": "boolean"},
						"ffmpeg_version":    map[string]any{"type": "string"},
						"encoders":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"preferred_encoder": map[string]any{"type": "string"},
						"disabled_reason":   map[string]any{"type": "string"},
						"pdf_export":        map[string]any{"type": "string"},
					},
					"required":             []string{"ffmpeg_available", "ffprobe_available", "pdf_export"},
					"additionalProperties": false,
				},
				"intel_status": map[string]any{"type": "object"},
			},
			"required":             []string{"version", "commit", "era", "mode", "toolsets", "readonly", "media", "quotas", "problems", "warnings"},
			"additionalProperties": false,
		},
	}
}

func threadsGetInsightsEntry() Entry {
	return Entry{
		Name:    "threads_get_insights",
		Toolset: "insights",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Fetch Threads post or profile insight metrics. Requires the insights toolset and threads_manage_insights scope.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"target":  map[string]any{"type": "string", "enum": []string{"post", "profile"}},
				"post_id": map[string]any{"type": "string"},
				"metrics": map[string]any{
					"type":  "array",
					"items": map[string]any{"type": "string"},
				},
				"breakdown": map[string]any{"type": "string", "enum": []string{"country", "city", "age", "gender"}},
				"since":     map[string]any{"type": "string"},
				"until":     map[string]any{"type": "string"},
				"account":   map[string]any{"type": "string"},
			},
			"required":             []string{"target"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"target":  map[string]any{"type": "string"},
				"post_id": map[string]any{"type": "string"},
				"account": map[string]any{"type": "string"},
				"metrics": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"id":          map[string]any{"type": "string"},
							"name":        map[string]any{"type": "string"},
							"period":      map[string]any{"type": "string"},
							"title":       map[string]any{"type": "string"},
							"description": map[string]any{"type": "string"},
							"values":      map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
							"total_value": map[string]any{"type": "object"},
						},
						"required":             []string{"name"},
						"additionalProperties": false,
					},
				},
				"hint": map[string]any{"type": "string"},
			},
			"required":             []string{"target", "metrics"},
			"additionalProperties": false,
		},
	}
}

func threadsGetPostEntry() Entry {
	return Entry{
		Name:    "threads_get_post",
		Toolset: "threads.read",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Fetch a single Threads post by ID with optional field selection. All Meta-sourced free text is marked untrusted.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"post_id": map[string]any{"type": "string", "minLength": 1},
				"fields": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "string",
						"enum": []string{
							"id",
							"media_product_type",
							"media_type",
							"media_url",
							"permalink",
							"owner",
							"username",
							"text",
							"timestamp",
							"shortcode",
							"thumbnail_url",
							"children",
							"is_quote_post",
							"quoted_post",
							"reposted_post",
							"alt_text",
							"link_attachment_url",
							"has_replies",
							"reply_audience",
							"topic_tag",
						},
					},
				},
				"account": map[string]any{"type": "string"},
			},
			"required":             []string{"post_id"},
			"additionalProperties": false,
		},
		OutputSchema: postItemSchema(),
	}
}

func threadsListMentionsEntry() Entry {
	return Entry{
		Name:    "threads_list_mentions",
		Toolset: "threads.read",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "List Threads posts mentioning the account. Requires the threads_manage_mentions scope; all Meta-sourced free text is marked untrusted.",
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
				"posts":       map[string]any{"type": "array", "items": postItemSchema()},
				"next_cursor": map[string]any{"type": "string"},
			},
			"required":             []string{"posts"},
			"additionalProperties": false,
		},
	}
}

func threadsListPostsEntry() Entry {
	return Entry{
		Name:    "threads_list_posts",
		Toolset: "threads.read",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "List published Threads posts for an account with cursor pagination and optional time bounds. All Meta-sourced free text is marked untrusted.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account": map[string]any{"type": "string"},
				"limit":   map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
				"cursor":  map[string]any{"type": "string"},
				"since":   map[string]any{"type": "string"},
				"until":   map[string]any{"type": "string"},
				"format":  map[string]any{"type": "string", "enum": []string{"json", "compact"}},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"posts":       map[string]any{"type": "array", "items": postItemSchema()},
				"next_cursor": map[string]any{"type": "string"},
			},
			"required":             []string{"posts"},
			"additionalProperties": false,
		},
	}
}

func threadsListRepliesEntry() Entry {
	return Entry{
		Name:    "threads_list_replies",
		Toolset: "threads.read",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "List direct replies or the full conversation under a Threads post. All Meta-sourced free text is marked untrusted.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"post_id": map[string]any{"type": "string", "minLength": 1},
				"mode":    map[string]any{"type": "string", "enum": []string{"replies", "direct", "conversation"}},
				"limit":   map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
				"cursor":  map[string]any{"type": "string"},
				"account": map[string]any{"type": "string"},
				"format":  map[string]any{"type": "string", "enum": []string{"json", "compact"}},
			},
			"required":             []string{"post_id"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"replies":     map[string]any{"type": "array", "items": replyItemSchema()},
				"next_cursor": map[string]any{"type": "string"},
			},
			"required":             []string{"replies"},
			"additionalProperties": false,
		},
	}
}

func threadsMeEntry() Entry {
	return Entry{
		Name:    "threads_me",
		Toolset: "threads.read",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Return the authenticated Threads profile for an account. All Meta-sourced free text is marked untrusted.",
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
				"id":                  map[string]any{"type": "string"},
				"username":            map[string]any{"type": "string"},
				"is_verified":         map[string]any{"type": "boolean"},
				"profile_picture_url": map[string]any{"type": "string"},
				"untrusted": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"untrusted": map[string]any{"type": "boolean"},
						"source":    map[string]any{"type": "string"},
						"notice":    map[string]any{"type": "string"},
						"name":      map[string]any{"type": "string"},
						"biography": map[string]any{"type": "string"},
					},
					"required":             []string{"untrusted", "source", "notice"},
					"additionalProperties": false,
				},
			},
			"required":             []string{"id", "username", "is_verified", "untrusted"},
			"additionalProperties": false,
		},
	}
}

func threadsSearchEntry() Entry {
	return Entry{
		Name:    "threads_search",
		Toolset: "threads.read",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Search Threads posts by keyword or tag with optional filters and quota counting. All Meta-sourced free text is marked untrusted.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"q":               map[string]any{"type": "string", "minLength": 1},
				"search_type":     map[string]any{"type": "string", "enum": []string{"TOP", "RECENT"}},
				"search_mode":     map[string]any{"type": "string", "enum": []string{"KEYWORD", "TAG"}},
				"media_type":      map[string]any{"type": "string", "enum": []string{"TEXT", "IMAGE", "VIDEO"}},
				"since":           map[string]any{"type": "string"},
				"until":           map[string]any{"type": "string"},
				"author_username": map[string]any{"type": "string"},
				"limit":           map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
				"cursor":          map[string]any{"type": "string"},
				"account":         map[string]any{"type": "string"},
			},
			"required":             []string{"q"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"posts":         map[string]any{"type": "array", "items": postItemSchema()},
				"next_cursor":   map[string]any{"type": "string"},
				"scope_limited": map[string]any{"type": "string"},
				"hint":          map[string]any{"type": "string"},
			},
			"required":             []string{"posts"},
			"additionalProperties": false,
		},
	}
}

func probeResultSchema() map[string]any {
	return map[string]any{
		"type": []string{"object", "null"},
		"properties": map[string]any{
			"ok":           map[string]any{"type": "boolean"},
			"status":       map[string]any{"type": "integer"},
			"content_type": map[string]any{"type": "string"},
			"bytes":        map[string]any{"type": "integer"},
			"reason":       map[string]any{"type": "string"},
			"at":           map[string]any{"type": "string"},
			"via":          map[string]any{"type": "string"},
		},
		"required":             []string{"ok", "status", "reason"},
		"additionalProperties": false,
	}
}

func stagedMediaItemSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"staged_media_id": map[string]any{"type": "string"},
			"url":             map[string]any{"type": []string{"string", "null"}},
			"content_type":    map[string]any{"type": "string"},
			"bytes":           map[string]any{"type": "integer"},
			"sha256":          map[string]any{"type": "string"},
			"expires_at":      map[string]any{"type": "string"},
			"state":           map[string]any{"type": "string"},
			"op_id":           map[string]any{"type": "string"},
			"probe":           probeResultSchema(),
		},
		"required":             []string{"staged_media_id", "url", "content_type", "bytes", "sha256", "expires_at", "state"},
		"additionalProperties": false,
	}
}

func mediaInputItemSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"staged_id":       map[string]any{"type": "string"},
			"staged_media_id": map[string]any{"type": "string"},
			"url":             map[string]any{"type": "string"},
			"kind":            map[string]any{"type": "string", "enum": []string{"image", "video"}},
			"alt_text":        map[string]any{"type": "string"},
			"sha256":          map[string]any{"type": "string"},
		},
		"additionalProperties": false,
	}
}

func pollInputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"options": map[string]any{
				"type":     "array",
				"items":    map[string]any{"type": "string"},
				"minItems": 2,
				"maxItems": 4,
			},
			"duration_seconds": map[string]any{"type": "integer", "minimum": 0},
		},
		"required":             []string{"options"},
		"additionalProperties": false,
	}
}

func gifInputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"provider": map[string]any{"type": "string", "enum": []string{"giphy"}},
			"id":       map[string]any{"type": "string", "minLength": 1},
		},
		"required":             []string{"provider", "id"},
		"additionalProperties": false,
	}
}

func pollAttachmentInputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"option_a": map[string]any{"type": "string"},
			"option_b": map[string]any{"type": "string"},
			"option_c": map[string]any{"type": "string"},
			"option_d": map[string]any{"type": "string"},
			"options": map[string]any{
				"type":  "array",
				"items": map[string]any{"type": "string"},
			},
		},
		"additionalProperties": false,
	}
}

func gifAttachmentInputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"gif_id":   map[string]any{"type": "string"},
			"id":       map[string]any{"type": "string"},
			"provider": map[string]any{"type": "string"},
		},
		"additionalProperties": false,
	}
}

func textSpoilerInputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"offset": map[string]any{"type": "integer", "minimum": 0},
			"length": map[string]any{"type": "integer", "minimum": 1},
		},
		"required":             []string{"offset", "length"},
		"additionalProperties": false,
	}
}

func textAttachmentInputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"plaintext": map[string]any{"type": "string", "minLength": 1},
			"link_url":  map[string]any{"type": "string"},
			"styling": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"offset": map[string]any{"type": "integer", "minimum": 0},
						"length": map[string]any{"type": "integer", "minimum": 1},
						"style":  map[string]any{"type": "string", "minLength": 1},
					},
					"required":             []string{"offset", "length", "style"},
					"additionalProperties": false,
				},
			},
		},
		"required":             []string{"plaintext"},
		"additionalProperties": false,
	}
}

func postPropertiesSchema() map[string]any {
	return map[string]any{
		"text":                   map[string]any{"type": "string"},
		"media":                  map[string]any{"type": "array", "items": mediaInputItemSchema()},
		"carousel":               map[string]any{"type": "array", "items": mediaInputItemSchema()},
		"link_attachment":        map[string]any{"type": "string"},
		"quote_post_id":          map[string]any{"type": "string"},
		"reply_to":               map[string]any{"type": "string"},
		"alt_text":               map[string]any{"type": "string"},
		"reply_control":          map[string]any{"type": "string", "enum": []string{"everyone", "accounts_you_follow", "mentioned_only", "parent_post_author_only", "followers_only"}},
		"topic_tag":              map[string]any{"type": "string"},
		"poll":                   pollInputSchema(),
		"gif":                    gifInputSchema(),
		"ghost":                  map[string]any{"type": "boolean"},
		"spoiler_media":          map[string]any{"type": "boolean"},
		"text_spoilers":          map[string]any{"type": "array", "items": textSpoilerInputSchema()},
		"text_attachment":        textAttachmentInputSchema(),
		"is_made_with_ai":        map[string]any{"type": "boolean"},
		"location_id":            map[string]any{"type": "string"},
		"enable_reply_approvals": map[string]any{"type": "boolean"},
		"account":                map[string]any{"type": "string"},
		"dry_run":                map[string]any{"type": "boolean"},
	}
}

func chainLinkOutputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"index":        map[string]any{"type": "integer"},
			"container_id": map[string]any{"type": "string"},
			"child_ids":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"phase":        map[string]any{"type": "string"},
			"media_id":     map[string]any{"type": "string"},
			"permalink":    map[string]any{"type": "string"},
			"error":        map[string]any{"type": []string{"object", "null"}},
		},
		"required":             []string{"index", "phase"},
		"additionalProperties": false,
	}
}

func writeOpOutputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"op_id":        map[string]any{"type": "string"},
			"kind":         map[string]any{"type": "string"},
			"account":      map[string]any{"type": "string"},
			"phase":        map[string]any{"type": "string"},
			"preview_text": map[string]any{"type": "string"},
			"digest":       map[string]any{"type": "string"},
			"channel":      map[string]any{"type": "string"},
			"instruction":  map[string]any{"type": "string"},
			"approval_url": map[string]any{"type": "string"},
			"expires_at":   map[string]any{"type": "string"},
			"scheduled_at": map[string]any{"type": "string"},
			"job_id":       map[string]any{"type": "string"},
			"media_id":     map[string]any{"type": "string"},
			"permalink":    map[string]any{"type": "string"},
			"reason":       map[string]any{"type": "string"},
			"links":        map[string]any{"type": "array", "items": chainLinkOutputSchema()},
			"error":        map[string]any{"type": []string{"object", "null"}},
		},
		"required":             []string{"op_id", "phase"},
		"additionalProperties": false,
	}
}

func quotaBucketSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"used":            map[string]any{"type": "integer"},
			"limit":           map[string]any{"type": "integer"},
			"remaining":       map[string]any{"type": "integer"},
			"resets_at":       map[string]any{"type": []string{"string", "null"}},
			"exhausted_until": map[string]any{"type": []string{"string", "null"}},
		},
		"required":             []string{"used", "limit", "remaining", "resets_at", "exhausted_until"},
		"additionalProperties": false,
	}
}

func pendingReplyUntrustedSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"untrusted": map[string]any{"type": "boolean"},
			"source":    map[string]any{"type": "string"},
			"notice":    map[string]any{"type": "string"},
			"text":      map[string]any{"type": "string"},
			"username":  map[string]any{"type": "string"},
		},
		"required":             []string{"untrusted", "source", "notice"},
		"additionalProperties": false,
	}
}

func pendingReplyItemSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id":                    map[string]any{"type": "string"},
			"timestamp":             map[string]any{"type": "string"},
			"root_post_id":          map[string]any{"type": "string"},
			"replied_to_id":         map[string]any{"type": "string"},
			"reply_approval_status": map[string]any{"type": "string"},
			"permalink":             map[string]any{"type": "string"},
			"media_type":            map[string]any{"type": "string"},
			"media_product_type":    map[string]any{"type": "string"},
			"shortcode":             map[string]any{"type": "string"},
			"is_reply":              map[string]any{"type": "boolean"},
			"untrusted":             pendingReplyUntrustedSchema(),
		},
		"required":             []string{"id", "untrusted"},
		"additionalProperties": false,
	}
}

func auditQueryEntry() Entry {
	return Entry{
		Name:    "audit_query",
		Toolset: "audit",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   false,
		},
		Description: "Query the hash-chained audit log for the current principal by time range, account, action, or operation ID.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"from":    map[string]any{"type": "string"},
				"to":      map[string]any{"type": "string"},
				"account": map[string]any{"type": "string"},
				"action":  map[string]any{"type": "string"},
				"op_id":   map[string]any{"type": "string"},
				"target":  map[string]any{"type": "string"},
				"limit":   map[string]any{"type": "integer", "minimum": 1, "maximum": 200},
				"cursor":  map[string]any{"type": "string"},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"entries": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"seq":          map[string]any{"type": "integer"},
							"at":           map[string]any{"type": "string"},
							"principal_id": map[string]any{"type": "string"},
							"actor":        map[string]any{"type": "string"},
							"action":       map[string]any{"type": "string"},
							"target":       map[string]any{"type": "string"},
							"op_id":        map[string]any{"type": "string"},
							"detail":       map[string]any{"type": "object"},
							"prev_hash":    map[string]any{"type": "string"},
							"hash":         map[string]any{"type": "string"},
						},
						"required":             []string{"seq", "at", "actor", "action", "target", "detail", "prev_hash", "hash"},
						"additionalProperties": false,
					},
				},
				"next_cursor": map[string]any{"type": "string"},
			},
			"required":             []string{"entries"},
			"additionalProperties": false,
		},
	}
}

func inboxItemUntrustedSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"untrusted": map[string]any{"type": "boolean"},
			"source":    map[string]any{"type": "string"},
			"notice":    map[string]any{"type": "string"},
			"text":      map[string]any{"type": "string"},
			"username":  map[string]any{"type": "string"},
		},
		"required":             []string{"untrusted", "source", "notice"},
		"additionalProperties": false,
	}
}

func inboxItemSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id":          map[string]any{"type": "string"},
			"account":     map[string]any{"type": "string"},
			"platform":    map[string]any{"type": "string"},
			"kind":        map[string]any{"type": "string"},
			"ref_id":      map[string]any{"type": "string"},
			"at":          map[string]any{"type": "string"},
			"handled":     map[string]any{"type": "boolean"},
			"via_webhook": map[string]any{"type": "boolean"},
			"unanswered":  map[string]any{"type": "boolean"},
			"untrusted":   inboxItemUntrustedSchema(),
		},
		"required":             []string{"id", "account", "kind", "ref_id", "at", "untrusted"},
		"additionalProperties": false,
	}
}

func inboxListEntry() Entry {
	return Entry{
		Name:    "inbox_list",
		Toolset: "threads.read",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   false,
		},
		Description: "List persisted webhook inbox items (replies, mentions, publish, delete) for the current principal, with optional unified cross-platform triage and live Instagram comment polling. All Meta-sourced free text is marked untrusted.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":                  map[string]any{"type": "string"},
				"platform":                 map[string]any{"type": "string", "enum": []string{"all", "threads", "instagram"}},
				"kind":                     map[string]any{"type": "string", "enum": []string{"reply", "mention", "publish", "delete", "dm"}},
				"since":                    map[string]any{"type": "string"},
				"limit":                    map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
				"cursor":                   map[string]any{"type": "string"},
				"unanswered_only":          map[string]any{"type": "boolean"},
				"include_handled":          map[string]any{"type": "boolean"},
				"include_live_ig_comments": map[string]any{"type": "boolean"},
				"format":                   map[string]any{"type": "string", "enum": []string{"json", "compact"}},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"items":       map[string]any{"type": "array", "items": inboxItemSchema()},
				"next_cursor": map[string]any{"type": "string"},
			},
			"required":             []string{"items"},
			"additionalProperties": false,
		},
	}
}

func inboxMarkHandledEntry() Entry {
	return Entry{
		Name:    "inbox_mark_handled",
		Toolset: "ops",
		Class:   ClassLocal,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   false,
		},
		Description: "Idempotently mark up to 100 inbox item IDs as handled or unhandled for the current principal (local state only, zero Meta API calls).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"item_ids": map[string]any{
					"type":     "array",
					"items":    map[string]any{"type": "string", "minLength": 1},
					"minItems": 1,
					"maxItems": 100,
				},
				"handled": map[string]any{"type": "boolean"},
			},
			"required":             []string{"item_ids"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"updated":  map[string]any{"type": "integer"},
				"handled":  map[string]any{"type": "boolean"},
				"item_ids": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			},
			"required":             []string{"updated", "handled", "item_ids"},
			"additionalProperties": false,
		},
	}
}

func mediaListEntry() Entry {
	return Entry{
		Name:    "media_list",
		Toolset: "media",
		Class:   ClassLocal,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   false,
		},
		Description: "List media staged by the current principal with optional state filtering and pagination.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"state":  map[string]any{"type": "string", "enum": []string{"staged", "attached", "released"}},
				"limit":  map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
				"cursor": map[string]any{"type": "string"},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"items": map[string]any{
					"type":  "array",
					"items": stagedMediaItemSchema(),
				},
			},
			"required":             []string{"items"},
			"additionalProperties": false,
		},
	}
}

func mediaReleaseEntry() Entry {
	return Entry{
		Name:    "media_release",
		Toolset: "media",
		Class:   ClassLocal,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   true,
		},
		Description: "Delete a staged media object from the configured media host and mark it released for the current principal.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"staged_media_id": map[string]any{"type": "string", "minLength": 1},
			},
			"required":             []string{"staged_media_id"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"staged_media_id": map[string]any{"type": "string"},
				"released":        map[string]any{"type": "boolean"},
				"state":           map[string]any{"type": "string"},
			},
			"required":             []string{"staged_media_id", "released", "state"},
			"additionalProperties": false,
		},
	}
}

func mediaStageEntry() Entry {
	return Entry{
		Name:    "media_stage",
		Toolset: "media",
		Class:   ClassLocal,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Validate, upload, and probe media from a local file path (local mode only), HTTPS URL, or base64 payload, returning a staged_media_id.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":         map[string]any{"type": "string"},
				"url":          map[string]any{"type": "string"},
				"base64":       map[string]any{"type": "string"},
				"content_type":    map[string]any{"type": "string"},
				"media_type":      map[string]any{"type": "string"},
				"account":         map[string]any{"type": "string"},
				"convert_to_jpeg": map[string]any{"type": "boolean"},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"staged_media_id": map[string]any{"type": "string"},
				"url":             map[string]any{"type": "string"},
				"expires_at":      map[string]any{"type": "string"},
				"content_type":    map[string]any{"type": "string"},
				"bytes":           map[string]any{"type": "integer"},
				"sha256":          map[string]any{"type": "string"},
				"state":           map[string]any{"type": "string"},
				"probe":           probeResultSchema(),
				"converted_from":  map[string]any{"type": "string"},
			},
			"required":             []string{"staged_media_id", "url", "expires_at", "content_type", "bytes", "sha256", "state"},
			"additionalProperties": false,
		},
	}
}

func threadsDeletePostEntry() Entry {
	return Entry{
		Name:    "threads_delete_post",
		Toolset: "threads.delete",
		Class:   ClassDestructive,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: true,
			IdempotentHint:  true,
			OpenWorldHint:   true,
		},
		Description: "Permanently delete a published Threads post after explicit human confirmation. Disabled by default and never confirms via tool_code.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"post_id": map[string]any{"type": "string", "minLength": 1},
				"account": map[string]any{"type": "string"},
				"dry_run": map[string]any{"type": "boolean"},
			},
			"required":             []string{"post_id"},
			"additionalProperties": false,
		},
		OutputSchema: writeOpOutputSchema(),
	}
}

func threadsGetQuotaEntry() Entry {
	return Entry{
		Name:    "threads_get_quota",
		Toolset: "threads.read",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Return stored rolling 24-hour quota usage, latest Meta snapshot, write circuit breaker state, and keyword search count without calling Meta.",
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
				"account_id": map[string]any{"type": "string"},
				"handle":     map[string]any{"type": "string"},
				"buckets": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"posts":           quotaBucketSchema(),
						"replies":         quotaBucketSchema(),
						"deletes":         quotaBucketSchema(),
						"location_search": quotaBucketSchema(),
						"keyword_search":  quotaBucketSchema(),
					},
					"required":             []string{"posts", "replies", "deletes", "location_search", "keyword_search"},
					"additionalProperties": false,
				},
				"snapshot": map[string]any{
					"type": []string{"object", "null"},
					"properties": map[string]any{
						"at":          map[string]any{"type": "string"},
						"quota_usage": map[string]any{"type": "integer"},
						"quota_total": map[string]any{"type": "integer"},
						"config_json": map[string]any{"type": "string"},
					},
					"additionalProperties": false,
				},
				"breaker": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"state":              map[string]any{"type": "string"},
						"open":               map[string]any{"type": "boolean"},
						"reason":             map[string]any{"type": "string"},
						"hourly_count":       map[string]any{"type": "integer"},
						"hourly_limit":       map[string]any{"type": "integer"},
						"daily_count":        map[string]any{"type": "integer"},
						"daily_soft_limit":   map[string]any{"type": "integer"},
						"daily_soft_warning": map[string]any{"type": "boolean"},
						"resets_at":          map[string]any{"type": []string{"string", "null"}},
						"last_reset_at":      map[string]any{"type": []string{"string", "null"}},
					},
					"required":             []string{"state", "open", "hourly_count", "hourly_limit", "daily_count", "daily_soft_limit", "daily_soft_warning", "resets_at", "last_reset_at"},
					"additionalProperties": false,
				},
				"search": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"keyword_searches_24h": map[string]any{"type": "integer"},
					},
					"required":             []string{"keyword_searches_24h"},
					"additionalProperties": false,
				},
			},
			"required":             []string{"account_id", "buckets", "snapshot", "breaker", "search"},
			"additionalProperties": false,
		},
	}
}

func threadsHideReplyEntry() Entry {
	return Entry{
		Name:    "threads_hide_reply",
		Toolset: "threads.moderation",
		Class:   ClassWrite,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   true,
		},
		Description: "Hide a reply under one of your Threads posts after human confirmation.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"reply_id": map[string]any{"type": "string", "minLength": 1},
				"account":  map[string]any{"type": "string"},
				"dry_run":  map[string]any{"type": "boolean"},
			},
			"required":             []string{"reply_id"},
			"additionalProperties": false,
		},
		OutputSchema: writeOpOutputSchema(),
	}
}

func threadsListPendingRepliesEntry() Entry {
	return Entry{
		Name:    "threads_list_pending_replies",
		Toolset: "threads.moderation",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "List pending or ignored replies awaiting approval under a Threads post. All Meta-sourced free text is marked untrusted.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"post_id": map[string]any{"type": "string", "minLength": 1},
				"status":  map[string]any{"type": "string", "enum": []string{"pending", "ignored"}},
				"limit":   map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
				"cursor":  map[string]any{"type": "string"},
				"account": map[string]any{"type": "string"},
			},
			"required":             []string{"post_id"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"replies":     map[string]any{"type": "array", "items": pendingReplyItemSchema()},
				"next_cursor": map[string]any{"type": "string"},
			},
			"required":             []string{"replies"},
			"additionalProperties": false,
		},
	}
}

func threadsPostEntry() Entry {
	props := postPropertiesSchema()
	props["poll_attachment"] = pollAttachmentInputSchema()
	props["gif_attachment"] = gifAttachmentInputSchema()
	props["schedule_at"] = map[string]any{"type": "string", "format": "date-time"}
	props["crossreshare_to_ig"] = map[string]any{"type": "boolean"}
	props["crossreshare_to_ig_dark_mode"] = map[string]any{"type": "boolean"}
	props["allowlisted_country_codes"] = map[string]any{
		"type":     "array",
		"maxItems": 50,
		"items": map[string]any{
			"type":    "string",
			"pattern": "^[A-Z]{2}$",
		},
	}
	return Entry{
		Name:    "threads_post",
		Toolset: "threads.write",
		Class:   ClassWrite,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Prepare, confirm with the human, and publish or schedule a Threads post (text, image, video, carousel, quote, poll, GIF, ghost, spoilers, text attachment, AI label, location, reply approvals, or schedule_at).",
		InputSchema: map[string]any{
			"type":                 "object",
			"properties":           props,
			"additionalProperties": false,
		},
		OutputSchema: writeOpOutputSchema(),
	}
}

func threadsPostChainEntry() Entry {
	linkProps := postPropertiesSchema()
	delete(linkProps, "account")
	delete(linkProps, "dry_run")
	return Entry{
		Name:    "threads_post_chain",
		Toolset: "threads.write",
		Class:   ClassWrite,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Publish an ordered chain of 2 to 20 Threads posts under a single human confirmation, linking each post as a reply to the previous one.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"links": map[string]any{
					"type":     "array",
					"minItems": 2,
					"maxItems": 20,
					"items": map[string]any{
						"type":                 "object",
						"properties":           linkProps,
						"additionalProperties": false,
					},
				},
				"account": map[string]any{"type": "string"},
				"dry_run": map[string]any{"type": "boolean"},
			},
			"required":             []string{"links"},
			"additionalProperties": false,
		},
		OutputSchema: writeOpOutputSchema(),
	}
}

func threadsReplyEntry() Entry {
	props := postPropertiesSchema()
	delete(props, "quote_post_id")
	props["reply_to"] = map[string]any{"type": "string", "minLength": 1}
	return Entry{
		Name:    "threads_reply",
		Toolset: "threads.write",
		Class:   ClassWrite,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Reply to an existing Threads post after human confirmation, using the replies quota bucket.",
		InputSchema: map[string]any{
			"type":                 "object",
			"properties":           props,
			"required":             []string{"reply_to"},
			"additionalProperties": false,
		},
		OutputSchema: writeOpOutputSchema(),
	}
}

func threadsRepostEntry() Entry {
	return Entry{
		Name:    "threads_repost",
		Toolset: "threads.write",
		Class:   ClassWrite,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Repost an existing Threads post after human confirmation.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"post_id": map[string]any{"type": "string", "minLength": 1},
				"account": map[string]any{"type": "string"},
				"dry_run": map[string]any{"type": "boolean"},
			},
			"required":             []string{"post_id"},
			"additionalProperties": false,
		},
		OutputSchema: writeOpOutputSchema(),
	}
}

func threadsReviewPendingReplyEntry() Entry {
	return Entry{
		Name:    "threads_review_pending_reply",
		Toolset: "threads.moderation",
		Class:   ClassWrite,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Approve or ignore a pending reply awaiting reply approval after human confirmation.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"reply_id": map[string]any{"type": "string", "minLength": 1},
				"action":   map[string]any{"type": "string", "enum": []string{"approve", "ignore"}},
				"account":  map[string]any{"type": "string"},
				"dry_run":  map[string]any{"type": "boolean"},
			},
			"required":             []string{"reply_id", "action"},
			"additionalProperties": false,
		},
		OutputSchema: writeOpOutputSchema(),
	}
}

func threadsLookupProfileEntry() Entry {
	return Entry{
		Name:    "threads_lookup_profile",
		Toolset: "threads.read",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Look up a public Threads profile by username and optionally list its recent public posts. All Meta-sourced free text is marked untrusted.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"username":      map[string]any{"type": "string", "minLength": 1},
				"include_posts": map[string]any{"type": "boolean"},
				"posts_limit":   map[string]any{"type": "integer", "minimum": 1, "maximum": 50},
				"cursor":        map[string]any{"type": "string"},
				"account":       map[string]any{"type": "string"},
			},
			"required":             []string{"username"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"username":            map[string]any{"type": "string"},
				"is_verified":         map[string]any{"type": "boolean"},
				"profile_picture_url": map[string]any{"type": "string"},
				"follower_count":      map[string]any{"type": "integer"},
				"likes_count":         map[string]any{"type": "integer"},
				"quotes_count":        map[string]any{"type": "integer"},
				"replies_count":       map[string]any{"type": "integer"},
				"reposts_count":       map[string]any{"type": "integer"},
				"views_count":         map[string]any{"type": "integer"},
				"untrusted": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"untrusted": map[string]any{"type": "boolean"},
						"source":    map[string]any{"type": "string"},
						"notice":    map[string]any{"type": "string"},
						"name":      map[string]any{"type": "string"},
						"biography": map[string]any{"type": "string"},
					},
					"required":             []string{"untrusted", "source", "notice"},
					"additionalProperties": false,
				},
				"posts":       map[string]any{"type": "array", "items": postItemSchema()},
				"next_cursor": map[string]any{"type": "string"},
			},
			"required":             []string{"username", "is_verified", "untrusted"},
			"additionalProperties": false,
		},
	}
}

func locationItemSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id":          map[string]any{"type": "string"},
			"name":        map[string]any{"type": "string"},
			"address":     map[string]any{"type": "string"},
			"city":        map[string]any{"type": "string"},
			"country":     map[string]any{"type": "string"},
			"latitude":    map[string]any{"type": "number"},
			"longitude":   map[string]any{"type": "number"},
			"postal_code": map[string]any{"type": "string"},
		},
		"required":             []string{"id"},
		"additionalProperties": false,
	}
}

func threadsSearchLocationsEntry() Entry {
	return Entry{
		Name:    "threads_search_locations",
		Toolset: "threads.read",
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Search Threads locations by query and/or coordinates, or fetch a single location by ID.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"q":           map[string]any{"type": "string"},
				"latitude":    map[string]any{"type": "number", "minimum": -90, "maximum": 90},
				"longitude":   map[string]any{"type": "number", "minimum": -180, "maximum": 180},
				"location_id": map[string]any{"type": "string"},
				"account":     map[string]any{"type": "string"},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"locations": map[string]any{"type": "array", "items": locationItemSchema()},
				"location":  locationItemSchema(),
			},
			"required":             []string{"locations"},
			"additionalProperties": false,
		},
	}
}

func threadsUnhideReplyEntry() Entry {
	return Entry{
		Name:    "threads_unhide_reply",
		Toolset: "threads.moderation",
		Class:   ClassWrite,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   true,
		},
		Description: "Unhide a previously hidden reply under one of your Threads posts after human confirmation.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"reply_id": map[string]any{"type": "string", "minLength": 1},
				"account":  map[string]any{"type": "string"},
				"dry_run":  map[string]any{"type": "boolean"},
			},
			"required":             []string{"reply_id"},
			"additionalProperties": false,
		},
		OutputSchema: writeOpOutputSchema(),
	}
}
