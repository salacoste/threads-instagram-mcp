package tools

// CRMCatalog returns the 6 Wave 11 EPIC-34 multi-step IG DM flow & encrypted lead CRM
// tool definitions in toolset ig.dm. These tools MUST only be registered behind double
// opt-in (--enable-ig-dm AND --enable-ig-autodm) (FR-319, FR-321, AC1).
// Entries are in canonical lexicographical order.
func CRMCatalog() []Entry {
	return []Entry{
		crmLeadDeleteEntry(),
		crmLeadsListEntry(),
		igDMFlowDeleteEntry(),
		igDMFlowListEntry(),
		igDMFlowSetEntry(),
		igDMFlowSimulateEntry(),
	}
}

// CRMTools returns the 6 Wave 11 EPIC-34 CRM and DM flow tools (alias of CRMCatalog).
func CRMTools() []Entry {
	return CRMCatalog()
}

func crmFlowSummarySchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id":              map[string]any{"type": "string"},
			"account_id":      map[string]any{"type": "string"},
			"name":            map[string]any{"type": "string"},
			"trigger_kind":    map[string]any{"type": "string", "enum": []string{"comment_keyword", "dm_keyword", "ice_breaker"}},
			"trigger_config":  map[string]any{"type": "object"},
			"entry_node_id":   map[string]any{"type": "string"},
			"current_version": map[string]any{"type": "integer"},
			"enabled":         map[string]any{"type": "boolean"},
			"hourly_cap":      map[string]any{"type": "integer"},
			"stats_started":   map[string]any{"type": "integer"},
			"stats_completed": map[string]any{"type": "integer"},
			"created_at":      map[string]any{"type": "string"},
			"updated_at":      map[string]any{"type": "string"},
		},
		"required":             []string{"id", "account_id", "name", "trigger_kind", "entry_node_id", "current_version", "enabled", "hourly_cap"},
		"additionalProperties": false,
	}
}

func crmContactViewSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id":              map[string]any{"type": "string"},
			"account_id":      map[string]any{"type": "string"},
			"igsid":           map[string]any{"type": "string"},
			"username":        map[string]any{"type": "string"},
			"has_email":       map[string]any{"type": "boolean"},
			"email":           map[string]any{"type": "string"},
			"email_masked":    map[string]any{"type": "string"},
			"custom_fields":   map[string]any{"type": "object"},
			"tags":            map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"consent_at":      map[string]any{"type": "string"},
			"consent_source":  map[string]any{"type": "string"},
			"consent_flow_id": map[string]any{"type": "string"},
			"created_at":      map[string]any{"type": "string"},
			"updated_at":      map[string]any{"type": "string"},
		},
		"required":             []string{"id", "account_id", "igsid", "has_email", "tags"},
		"additionalProperties": false,
	}
}

func igDMFlowSetEntry() Entry {
	return Entry{
		Name:    "ig_dm_flow_set",
		Toolset: ToolsetIGDM,
		Class:   ClassWrite,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Create or update a versioned multi-step Instagram DM lead-capture flow DAG (defaults to enabled=false, hourly_cap<=700) after human confirmation. Requires both --enable-ig-dm and --enable-ig-autodm.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":       map[string]any{"type": "string"},
				"flow_id":       map[string]any{"type": "string"},
				"name":          map[string]any{"type": "string", "minLength": 1, "maxLength": 120},
				"trigger_kind":  map[string]any{"type": "string", "enum": []string{"comment_keyword", "dm_keyword", "ice_breaker"}},
				"trigger_config": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"media_id":            map[string]any{"type": "string"},
						"match_mode":          map[string]any{"type": "string", "enum": []string{"any", "contains", "word", "exact"}},
						"keywords":            map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"exclude":             map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"ice_breaker_payload": map[string]any{"type": "string"},
					},
					"additionalProperties": false,
				},
				"entry_node_id": map[string]any{"type": "string", "minLength": 1},
				"dag_json":      map[string]any{"description": "Flow DAG JSON object or encoded JSON string with up to 50 acyclic nodes."},
				"hourly_cap":    map[string]any{"type": "integer", "minimum": 1, "maximum": 700},
				"enabled":       map[string]any{"type": "boolean"},
				"dry_run":       map[string]any{"type": "boolean"},
			},
			"required":             []string{"name", "trigger_kind", "entry_node_id", "dag_json"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"op_id":           map[string]any{"type": "string"},
				"account":         map[string]any{"type": "string"},
				"phase":           map[string]any{"type": "string"},
				"confirm_channel": map[string]any{"type": "string"},
				"flow":            crmFlowSummarySchema(),
				"preview_text":    map[string]any{"type": "string"},
				"payload_digest":  map[string]any{"type": "string"},
				"planned_calls":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			},
			"required":             []string{"phase"},
			"additionalProperties": false,
		},
	}
}

func igDMFlowListEntry() Entry {
	return Entry{
		Name:    "ig_dm_flow_list",
		Toolset: ToolsetIGDM,
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   false,
		},
		Description: "List configured multi-step Instagram DM lead-capture flows, versions, active status, session counters, and hourly caps for the current principal. Requires both --enable-ig-dm and --enable-ig-autodm.",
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
				"account": map[string]any{"type": "string"},
				"flows": map[string]any{
					"type":  "array",
					"items": crmFlowSummarySchema(),
				},
			},
			"required":             []string{"flows"},
			"additionalProperties": false,
		},
	}
}

func igDMFlowSimulateEntry() Entry {
	return Entry{
		Name:    "ig_dm_flow_simulate",
		Toolset: ToolsetIGDM,
		Class:   ClassLocal,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   false,
		},
		Description: "Run a pure dry-run simulation of a multi-step IG DM flow DAG over mock events (comment, quick reply, email, resume) with 0 Meta calls and 0 outbox HTTP calls. Requires both --enable-ig-dm and --enable-ig-autodm.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"flow_id":        map[string]any{"type": "string"},
				"trigger_kind":   map[string]any{"type": "string", "enum": []string{"comment_keyword", "dm_keyword", "ice_breaker"}},
				"trigger_config": map[string]any{"type": "object"},
				"entry_node_id":  map[string]any{"type": "string"},
				"dag_json":       map[string]any{},
				"events": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"kind":                map[string]any{"type": "string", "enum": []string{"comment", "dm", "quick_reply", "postback", "resume"}},
							"text":                map[string]any{"type": "string"},
							"quick_reply_payload": map[string]any{"type": "string"},
							"postback_payload":    map[string]any{"type": "string"},
							"media_id":            map[string]any{"type": "string"},
							"offset_seconds":      map[string]any{"type": "integer", "minimum": 0},
						},
						"required":             []string{"kind"},
						"additionalProperties": false,
					},
				},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"valid":                 map[string]any{"type": "boolean"},
				"final_status":          map[string]any{"type": "string"},
				"current_node_id":       map[string]any{"type": "string"},
				"transitions":           map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
				"tags":                  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"captured_email_masked": map[string]any{"type": "string"},
				"consent_recorded":      map[string]any{"type": "boolean"},
				"webhook_payloads":      map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
				"policy_checks":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			},
			"required":             []string{"valid", "transitions", "tags", "webhook_payloads", "policy_checks"},
			"additionalProperties": false,
		},
	}
}

func igDMFlowDeleteEntry() Entry {
	return Entry{
		Name:    "ig_dm_flow_delete",
		Toolset: ToolsetIGDM,
		Class:   ClassDestructive,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: true,
			IdempotentHint:  true,
			OpenWorldHint:   false,
		},
		Description: "Permanently delete a multi-step Instagram DM flow definition and cancel its active sessions after human-only confirmation. Requires both --enable-ig-dm and --enable-ig-autodm.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"flow_id": map[string]any{"type": "string", "minLength": 1},
				"dry_run": map[string]any{"type": "boolean"},
			},
			"required":             []string{"flow_id"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"op_id":              map[string]any{"type": "string"},
				"flow_id":            map[string]any{"type": "string"},
				"phase":              map[string]any{"type": "string"},
				"confirm_channel":    map[string]any{"type": "string"},
				"deleted":            map[string]any{"type": "boolean"},
				"sessions_cancelled": map[string]any{"type": "integer"},
				"preview_text":       map[string]any{"type": "string"},
				"payload_digest":     map[string]any{"type": "string"},
			},
			"required":             []string{"phase"},
			"additionalProperties": false,
		},
	}
}

func crmLeadsListEntry() Entry {
	return Entry{
		Name:    "crm_leads_list",
		Toolset: ToolsetIGDM,
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   false,
		},
		Description: "List encrypted Instagram CRM leads with optional tag/email/consent filters as masked JSON or formula-neutralized CSV. Setting include_email=true emits an audit log record. Requires both --enable-ig-dm and --enable-ig-autodm.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":       map[string]any{"type": "string"},
				"tag":           map[string]any{"type": "string"},
				"has_email":     map[string]any{"type": "boolean"},
				"consent_only":  map[string]any{"type": "boolean"},
				"include_email": map[string]any{"type": "boolean"},
				"limit":         map[string]any{"type": "integer", "minimum": 1, "maximum": 200},
				"cursor":        map[string]any{"type": "string"},
				"format":        map[string]any{"type": "string", "enum": []string{"json", "csv"}},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":     map[string]any{"type": "string"},
				"format":      map[string]any{"type": "string"},
				"count":       map[string]any{"type": "integer"},
				"contacts":    map[string]any{"type": "array", "items": crmContactViewSchema()},
				"csv":         map[string]any{"type": "string"},
				"next_cursor": map[string]any{"type": "string"},
			},
			"required":             []string{"format", "count"},
			"additionalProperties": false,
		},
	}
}

func crmLeadDeleteEntry() Entry {
	return Entry{
		Name:    "crm_lead_delete",
		Toolset: ToolsetIGDM,
		Class:   ClassDestructive,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: true,
			IdempotentHint:  true,
			OpenWorldHint:   false,
		},
		Description: "Atomically execute GDPR Right-to-Erasure for a CRM lead (deletes contact & tags, scrubs session vars, cancels pending outbox webhooks, appends PII-free audit entry) after human-only confirmation. Requires both --enable-ig-dm and --enable-ig-autodm.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"contact_id": map[string]any{"type": "string", "minLength": 1},
				"dry_run":    map[string]any{"type": "boolean"},
			},
			"required":             []string{"contact_id"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"op_id":             map[string]any{"type": "string"},
				"contact_id":        map[string]any{"type": "string"},
				"phase":             map[string]any{"type": "string"},
				"confirm_channel":   map[string]any{"type": "string"},
				"sessions_scrubbed": map[string]any{"type": "integer"},
				"outbox_cancelled":  map[string]any{"type": "integer"},
				"erased_at":         map[string]any{"type": "string"},
				"preview_text":      map[string]any{"type": "string"},
				"payload_digest":    map[string]any{"type": "string"},
			},
			"required":             []string{"phase"},
			"additionalProperties": false,
		},
	}
}
