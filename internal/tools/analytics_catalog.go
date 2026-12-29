package tools

// ToolsetInsights is the toolset name for creator analytics and insights tools.
const ToolsetInsights = "insights"

// AnalyticsCatalog returns the Wave 8A EPIC-28 creator analytics tool definitions under
// ToolsetInsights ("insights"). All four tools are ClassLocal or ClassRead and remain
// enabled under --readonly (zero Meta writes).
func AnalyticsCatalog() []Entry {
	return []Entry{
		analyticsBestTimeEntry(),
		analyticsGrowthReportEntry(),
		analyticsMediaKitEntry(),
		analyticsSnapshotEntry(),
	}
}

func analyticsFormatStatsSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"format":              map[string]any{"type": "string"},
			"count":               map[string]any{"type": "integer"},
			"avg_views_or_reach":  map[string]any{"type": "number"},
			"avg_interactions":    map[string]any{"type": "number"},
			"avg_engagement_rate": map[string]any{"type": "number"},
		},
		"required":             []string{"format", "count", "avg_views_or_reach", "avg_interactions", "avg_engagement_rate"},
		"additionalProperties": false,
	}
}

func analyticsRankedPostSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id":              map[string]any{"type": "string"},
			"platform":        map[string]any{"type": "string"},
			"format":          map[string]any{"type": "string"},
			"timestamp":       map[string]any{"type": "string"},
			"permalink":       map[string]any{"type": "string"},
			"caption":         map[string]any{"type": "string"},
			"views_or_reach":  map[string]any{"type": "integer"},
			"interactions":    map[string]any{"type": "integer"},
			"engagement_rate": map[string]any{"type": "number"},
		},
		"required":             []string{"id", "format", "views_or_reach", "interactions", "engagement_rate"},
		"additionalProperties": false,
	}
}

func analyticsDemographicBucketSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"key":       map[string]any{"type": "string"},
			"value":     map[string]any{"type": "integer"},
			"share_pct": map[string]any{"type": "number"},
		},
		"required":             []string{"key", "value"},
		"additionalProperties": false,
	}
}

func analyticsSnapshotEntry() Entry {
	return Entry{
		Name:    "analytics_snapshot",
		Toolset: ToolsetInsights,
		Class:   ClassLocal,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Capture and persist a read-only longitudinal analytics snapshot (followers, period metrics, and up to 50 recent media items) for a Threads or Instagram account.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":              map[string]any{"type": "string"},
				"platform":             map[string]any{"type": "string", "enum": []string{"threads", "instagram"}},
				"include_recent_media": map[string]any{"type": "integer", "minimum": 0, "maximum": 50},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"snapshot_id":     map[string]any{"type": "string"},
				"account_id":      map[string]any{"type": "string"},
				"account":         map[string]any{"type": "string"},
				"platform":        map[string]any{"type": "string"},
				"captured_at":     map[string]any{"type": "string"},
				"followers_count": map[string]any{"type": "integer"},
				"media_count":     map[string]any{"type": "integer"},
				"media_sampled":   map[string]any{"type": "integer"},
				"period_metrics":  map[string]any{"type": "object"},
				"api_calls_made":  map[string]any{"type": "integer"},
			},
			"required":             []string{"snapshot_id", "account_id", "account", "platform", "captured_at", "followers_count", "media_count", "media_sampled", "period_metrics", "api_calls_made"},
			"additionalProperties": false,
		},
	}
}

func analyticsGrowthReportEntry() Entry {
	return Entry{
		Name:    "analytics_growth_report",
		Toolset: ToolsetInsights,
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Compute a period-over-period growth report with follower/reach/interaction deltas, engagement-rate post rankings, format breakdown, and posting cadence from analytics snapshots.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":          map[string]any{"type": "string"},
				"platform":         map[string]any{"type": "string", "enum": []string{"threads", "instagram"}},
				"period_days":      map[string]any{"type": "integer", "minimum": 1, "maximum": 90},
				"since":            map[string]any{"type": "string"},
				"until":            map[string]any{"type": "string"},
				"top_n":            map[string]any{"type": "integer", "minimum": 1, "maximum": 20},
				"include_markdown": map[string]any{"type": "boolean"},
				"refresh_snapshot": map[string]any{"type": "boolean"},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":                 map[string]any{"type": "string"},
				"platform":                map[string]any{"type": "string"},
				"period_start":            map[string]any{"type": "string"},
				"period_end":              map[string]any{"type": "string"},
				"snapshot_coverage":       map[string]any{"type": "string", "enum": []string{"full", "partial", "none"}},
				"coverage_note":           map[string]any{"type": "string"},
				"followers_start":         map[string]any{"type": "integer"},
				"followers_end":           map[string]any{"type": "integer"},
				"followers_delta":         map[string]any{"type": "integer"},
				"followers_pct":           map[string]any{"type": "number"},
				"views_or_reach_current":  map[string]any{"type": "integer"},
				"views_or_reach_previous": map[string]any{"type": "integer"},
				"views_or_reach_delta":    map[string]any{"type": "integer"},
				"views_or_reach_pct":      map[string]any{"type": "number"},
				"interactions_current":    map[string]any{"type": "integer"},
				"interactions_previous":   map[string]any{"type": "integer"},
				"interactions_delta":      map[string]any{"type": "integer"},
				"interactions_pct":        map[string]any{"type": "number"},
				"overall_engagement_rate": map[string]any{"type": "number"},
				"posting_cadence_per_week": map[string]any{"type": "number"},
				"format_breakdown":        map[string]any{"type": "array", "items": analyticsFormatStatsSchema()},
				"top_posts":               map[string]any{"type": "array", "items": analyticsRankedPostSchema()},
				"bottom_posts":            map[string]any{"type": "array", "items": analyticsRankedPostSchema()},
				"markdown":                map[string]any{"type": "string"},
				"api_calls_made":          map[string]any{"type": "integer"},
			},
			"required": []string{
				"account", "platform", "snapshot_coverage",
				"followers_start", "followers_end", "followers_delta", "followers_pct",
				"views_or_reach_current", "views_or_reach_previous", "views_or_reach_delta", "views_or_reach_pct",
				"interactions_current", "interactions_previous", "interactions_delta", "interactions_pct",
				"overall_engagement_rate", "posting_cadence_per_week",
				"format_breakdown", "top_posts", "bottom_posts", "api_calls_made",
			},
			"additionalProperties": false,
		},
	}
}

func analyticsBestTimeEntry() Entry {
	return Entry{
		Name:    "analytics_best_time",
		Toolset: ToolsetInsights,
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Compute top recommended (weekday, hour) publishing windows in any IANA timezone from historical post engagement and optional Instagram online_followers data.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":                  map[string]any{"type": "string"},
				"platform":                 map[string]any{"type": "string", "enum": []string{"threads", "instagram"}},
				"timezone":                 map[string]any{"type": "string"},
				"lookback_days":            map[string]any{"type": "integer", "minimum": 7, "maximum": 365},
				"include_online_followers": map[string]any{"type": "boolean"},
				"top_n":                    map[string]any{"type": "integer", "minimum": 1, "maximum": 20},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":               map[string]any{"type": "string"},
				"platform":              map[string]any{"type": "string"},
				"timezone":              map[string]any{"type": "string"},
				"total_posts_analyzed":  map[string]any{"type": "integer"},
				"used_online_followers": map[string]any{"type": "boolean"},
				"slots": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"weekday":                map[string]any{"type": "string"},
							"weekday_num":            map[string]any{"type": "integer"},
							"hour":                   map[string]any{"type": "integer"},
							"score":                  map[string]any{"type": "number"},
							"avg_engagement_rate":    map[string]any{"type": "number"},
							"online_followers_score": map[string]any{"type": "number"},
							"sample_size":            map[string]any{"type": "integer"},
							"confidence":             map[string]any{"type": "string", "enum": []string{"low", "medium", "high"}},
						},
						"required":             []string{"weekday", "weekday_num", "hour", "score", "avg_engagement_rate", "sample_size", "confidence"},
						"additionalProperties": false,
					},
				},
				"note":           map[string]any{"type": "string"},
				"api_calls_made": map[string]any{"type": "integer"},
			},
			"required":             []string{"account", "platform", "timezone", "total_posts_analyzed", "used_online_followers", "slots", "api_calls_made"},
			"additionalProperties": false,
		},
	}
}

func analyticsMediaKitEntry() Entry {
	return Entry{
		Name:    "analytics_media_kit",
		Toolset: ToolsetInsights,
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Build a unified brand-sponsorship Media Kit combining one or more Threads and Instagram accounts with top-3 demographics, 30d/90d format performance, top 5 posts, and ready-to-paste Markdown.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"creator_name": map[string]any{"type": "string"},
				"accounts": map[string]any{
					"type":  "array",
					"items": map[string]any{"type": "string"},
				},
				"include_markdown":     map[string]any{"type": "boolean"},
				"include_demographics": map[string]any{"type": "boolean"},
				"format":               map[string]any{"type": "string", "enum": []string{"markdown", "pdf", "both"}},
				"output_path":          map[string]any{"type": "string"},
				"brand": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"accent_hex":    map[string]any{"type": "string"},
						"tagline":       map[string]any{"type": "string"},
						"contact_email": map[string]any{"type": "string"},
						"website_url":   map[string]any{"type": "string"},
						"logo_path":     map[string]any{"type": "string"},
						"page_size":          map[string]any{"type": "string", "enum": []string{"A4", "Letter"}},
						"font_path":          map[string]any{"type": "string"},
						"font_override_path": map[string]any{"type": "string"},
						"rate_card": map[string]any{
							"type":     "array",
							"maxItems": 10,
							"items": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"deliverable": map[string]any{"type": "string"},
									"price":       map[string]any{"type": "string"},
									"notes":       map[string]any{"type": "string"},
								},
								"required":             []string{"deliverable", "price"},
								"additionalProperties": false,
							},
						},
					},
					"additionalProperties": false,
				},
				"include_thumbnails": map[string]any{"type": "boolean"},
				"include_pdf_base64": map[string]any{"type": "boolean"},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"creator_name":      map[string]any{"type": "string"},
				"generated_at":      map[string]any{"type": "string"},
				"total_followers":   map[string]any{"type": "integer"},
				"total_media_count": map[string]any{"type": "integer"},
				"accounts": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"account_id":              map[string]any{"type": "string"},
							"username":                map[string]any{"type": "string"},
							"platform":                map[string]any{"type": "string"},
							"followers_count":         map[string]any{"type": "integer"},
							"media_count":             map[string]any{"type": "integer"},
							"avg_engagement_rate_30d": map[string]any{"type": "number"},
							"avg_engagement_rate_90d": map[string]any{"type": "number"},
							"demographics": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"age":                map[string]any{"type": "array", "items": analyticsDemographicBucketSchema()},
									"gender":             map[string]any{"type": "array", "items": analyticsDemographicBucketSchema()},
									"country":            map[string]any{"type": "array", "items": analyticsDemographicBucketSchema()},
									"city":               map[string]any{"type": "array", "items": analyticsDemographicBucketSchema()},
									"privacy_floor_note": map[string]any{"type": "string"},
								},
								"additionalProperties": false,
							},
							"stats_30d": map[string]any{"type": "array", "items": analyticsFormatStatsSchema()},
							"stats_90d": map[string]any{"type": "array", "items": analyticsFormatStatsSchema()},
						},
						"required":             []string{"account_id", "username", "platform", "followers_count", "media_count", "stats_30d", "stats_90d", "avg_engagement_rate_30d", "avg_engagement_rate_90d"},
						"additionalProperties": false,
					},
				},
				"top_posts":        map[string]any{"type": "array", "items": analyticsRankedPostSchema()},
				"markdown":         map[string]any{"type": "string"},
				"api_calls_made":   map[string]any{"type": "integer"},
				"pdf_resource_uri": map[string]any{"type": "string"},
				"pdf_bytes":        map[string]any{"type": "integer"},
				"pdf_pages":        map[string]any{"type": "integer"},
				"pdf_sha256":       map[string]any{"type": "string"},
				"pdf_path":         map[string]any{"type": "string"},
				"pdf_base64":       map[string]any{"type": "string"},
			},
			"required":             []string{"total_followers", "total_media_count", "accounts", "top_posts", "api_calls_made"},
			"additionalProperties": false,
		},
	}
}
