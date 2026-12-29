package tools

// ToolsetMediaPrep is the opt-in toolset name for optional external ffmpeg media
// preparation tools (media_prepare_video, media_extract_cover).
const ToolsetMediaPrep = "media.prep"

// MediaPrepCatalog returns the Wave 10A EPIC-31 optional ffmpeg media preparation
// tool definitions under ToolsetMediaPrep ("media.prep"). Both tools are ClassLocal
// (zero Meta API writes) and are excluded from the 27-tool default startup profile.
func MediaPrepCatalog() []Entry {
	return []Entry{
		mediaExtractCoverEntry(),
		mediaPrepareVideoEntry(),
	}
}

func mediaPrepareVideoEntry() Entry {
	return Entry{
		Name:    "media_prepare_video",
		Toolset: ToolsetMediaPrep,
		Class:   ClassLocal,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   false,
		},
		Description: "Probe and normalize a local video file via optional external ffmpeg into a Meta-compliant MP4 (H.264 High@4.1 yuv420p, CFR, closed GOP, AAC 48kHz, faststart) for Instagram Reels, Stories, Carousels, or Threads.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":             map[string]any{"type": "string"},
				"target":           map[string]any{"type": "string", "enum": []string{"ig_reel", "ig_story", "ig_carousel", "threads_video"}},
				"aspect_mode":      map[string]any{"type": "string", "enum": []string{"crop", "pad_blur", "pad_black", "preserve"}},
				"fast_remux":       map[string]any{"type": "boolean"},
				"allow_hwaccel":    map[string]any{"type": "boolean"},
				"output_path":      map[string]any{"type": "string"},
				"auto_stage":       map[string]any{"type": "boolean"},
				"dry_run":          map[string]any{"type": "boolean"},
				"max_output_bytes": map[string]any{"type": "integer", "minimum": 1},
			},
			"required":             []string{"path"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"phase":               map[string]any{"type": "string"},
				"action":              map[string]any{"type": "string"},
				"encoder_used":        map[string]any{"type": "string"},
				"warnings":            map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"output_path":         map[string]any{"type": "string"},
				"staged_media_id":     map[string]any{"type": "string"},
				"staged_url":          map[string]any{"type": "string"},
				"size_bytes":          map[string]any{"type": "integer"},
				"elapsed_ms":          map[string]any{"type": "integer"},
				"input_probe":         map[string]any{"type": "object"},
				"output_probe":        map[string]any{"type": "object"},
				"ffmpeg_command_hint": map[string]any{"type": "string"},
			},
			"required":             []string{"phase"},
			"additionalProperties": false,
		},
	}
}

func mediaExtractCoverEntry() Entry {
	return Entry{
		Name:    "media_extract_cover",
		Toolset: ToolsetMediaPrep,
		Class:   ClassLocal,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   false,
		},
		Description: "Extract a single Meta-compliant baseline JPEG cover frame (<= 8 MiB) from a local video file using optional external ffmpeg.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":                map[string]any{"type": "string"},
				"strategy":            map[string]any{"type": "string", "enum": []string{"offset", "start", "middle", "thumbnail"}},
				"timestamp_ms":        map[string]any{"type": "integer", "minimum": 0},
				"max_width":           map[string]any{"type": "integer", "minimum": 160, "maximum": 2048},
				"contact_sheet_count": map[string]any{"type": "integer", "minimum": 4, "maximum": 6},
				"output_path":         map[string]any{"type": "string"},
				"auto_stage":          map[string]any{"type": "boolean"},
				"dry_run":             map[string]any{"type": "boolean"},
			},
			"required":             []string{"path"},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"phase":               map[string]any{"type": "string"},
				"output_path":         map[string]any{"type": "string"},
				"staged_media_id":     map[string]any{"type": "string"},
				"staged_url":          map[string]any{"type": "string"},
				"width":               map[string]any{"type": "integer"},
				"height":              map[string]any{"type": "integer"},
				"size_bytes":          map[string]any{"type": "integer"},
				"quality":             map[string]any{"type": "integer"},
				"timestamp_ms":        map[string]any{"type": "integer"},
				"contact_sheet_count": map[string]any{"type": "integer"},
				"columns":             map[string]any{"type": "integer"},
				"rows":                map[string]any{"type": "integer"},
				"tiles": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"index":        map[string]any{"type": "integer"},
							"timestamp_ms": map[string]any{"type": "integer"},
							"col":          map[string]any{"type": "integer"},
							"row":          map[string]any{"type": "integer"},
						},
						"required":             []string{"index", "timestamp_ms", "col", "row"},
						"additionalProperties": false,
					},
				},
				"ffmpeg_command_hint": map[string]any{"type": "string"},
			},
			"required":             []string{"phase"},
			"additionalProperties": false,
		},
	}
}
