package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

const (
	intelDefaultCadenceHours = 24
	intelMinCadenceHours     = 6
	intelMaxCadenceHours     = 168
	intelDefaultListLimit    = 25
	intelMaxListLimit        = 100
	intelMaxWatchlistIDs     = 25
	intelMaxTitleLen         = 200
	intelMaxNotesLen         = 2000
	intelMaxTags             = 10
)

var intelUsernamePattern = regexp.MustCompile(`^[a-z0-9._]{1,30}$`)

func decodeIntelStrict(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		trimmed = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return errs.InvalidArgument("args", fmt.Sprintf("invalid arguments: %v", err))
	}
	return nil
}

func validateIntelPlatform(raw string, required bool) (string, error) {
	p := strings.ToLower(strings.TrimSpace(raw))
	if p == "" {
		if required {
			return "", errs.InvalidArgument("platform", "platform is required (instagram or threads)")
		}
		return "", nil
	}
	switch p {
	case "instagram", "threads":
		return p, nil
	default:
		return "", errs.InvalidArgument("platform", fmt.Sprintf("unsupported platform %q; allowed: instagram, threads", raw))
	}
}

func normalizeIntelUsername(raw string) (string, error) {
	u := strings.TrimSpace(raw)
	u = strings.TrimPrefix(u, "@")
	u = strings.ToLower(strings.TrimSpace(u))
	if !intelUsernamePattern.MatchString(u) {
		return "", errs.InvalidArgument("target_username", "target_username must match ^[a-z0-9._]{1,30}$ (optional leading '@')")
	}
	return u, nil
}

// ---- intel_watchlist_manage ----------------------------------------------------------

// IntelWatchlistManageArgs holds validated arguments for intel_watchlist_manage.
type IntelWatchlistManageArgs struct {
	Action         string
	WatchlistID    string
	Platform       string
	Account        string
	TargetUsername string
	CadenceHours   int
	Status         string
}

type rawIntelWatchlistManageArgs struct {
	Action         string `json:"action"`
	WatchlistID    string `json:"watchlist_id"`
	Platform       string `json:"platform"`
	Account        string `json:"account"`
	TargetUsername string `json:"target_username"`
	CadenceHours   *int   `json:"cadence_hours"`
	Status         string `json:"status"`
}

// ParseIntelWatchlistManageArgs parses and validates arguments for intel_watchlist_manage.
func ParseIntelWatchlistManageArgs(raw json.RawMessage) (IntelWatchlistManageArgs, error) {
	var in rawIntelWatchlistManageArgs
	if err := decodeIntelStrict(raw, &in); err != nil {
		return IntelWatchlistManageArgs{}, err
	}

	action := strings.ToLower(strings.TrimSpace(in.Action))
	switch action {
	case "add", "pause", "resume", "remove", "list":
	default:
		return IntelWatchlistManageArgs{}, errs.InvalidArgument("action", "action must be one of: add, pause, resume, remove, list")
	}

	out := IntelWatchlistManageArgs{
		Action:       action,
		WatchlistID:  strings.TrimSpace(in.WatchlistID),
		Account:      strings.TrimSpace(in.Account),
		CadenceHours: intelDefaultCadenceHours,
	}

	switch action {
	case "add":
		plat, err := validateIntelPlatform(in.Platform, true)
		if err != nil {
			return IntelWatchlistManageArgs{}, err
		}
		out.Platform = plat
		uname, err := normalizeIntelUsername(in.TargetUsername)
		if err != nil {
			return IntelWatchlistManageArgs{}, err
		}
		out.TargetUsername = uname
		if in.CadenceHours != nil {
			if *in.CadenceHours < intelMinCadenceHours || *in.CadenceHours > intelMaxCadenceHours {
				return IntelWatchlistManageArgs{}, errs.InvalidArgument("cadence_hours", fmt.Sprintf("cadence_hours must be between %d and %d", intelMinCadenceHours, intelMaxCadenceHours))
			}
			out.CadenceHours = *in.CadenceHours
		}
	case "pause", "resume", "remove":
		if out.WatchlistID == "" {
			return IntelWatchlistManageArgs{}, errs.InvalidArgument("watchlist_id", "watchlist_id is required for action "+action)
		}
	case "list":
		plat, err := validateIntelPlatform(in.Platform, false)
		if err != nil {
			return IntelWatchlistManageArgs{}, err
		}
		out.Platform = plat
		st := strings.ToLower(strings.TrimSpace(in.Status))
		if st != "" && st != "active" && st != "paused" && st != "error" {
			return IntelWatchlistManageArgs{}, errs.InvalidArgument("status", "status must be one of: active, paused, error")
		}
		out.Status = st
	}
	return out, nil
}

// ---- intel_watchlist_sync ------------------------------------------------------------

// IntelWatchlistSyncArgs holds validated arguments for intel_watchlist_sync.
type IntelWatchlistSyncArgs struct {
	WatchlistID string
	Platform    string
	DryRun      bool
}

type rawIntelWatchlistSyncArgs struct {
	WatchlistID string `json:"watchlist_id"`
	Platform    string `json:"platform"`
	DryRun      bool   `json:"dry_run"`
}

// ParseIntelWatchlistSyncArgs parses and validates arguments for intel_watchlist_sync.
func ParseIntelWatchlistSyncArgs(raw json.RawMessage) (IntelWatchlistSyncArgs, error) {
	var in rawIntelWatchlistSyncArgs
	if err := decodeIntelStrict(raw, &in); err != nil {
		return IntelWatchlistSyncArgs{}, err
	}
	plat, err := validateIntelPlatform(in.Platform, false)
	if err != nil {
		return IntelWatchlistSyncArgs{}, err
	}
	return IntelWatchlistSyncArgs{
		WatchlistID: strings.TrimSpace(in.WatchlistID),
		Platform:    plat,
		DryRun:      in.DryRun,
	}, nil
}

// ---- intel_watchlist_benchmark -------------------------------------------------------

// IntelWatchlistBenchmarkArgs holds validated arguments for intel_watchlist_benchmark.
type IntelWatchlistBenchmarkArgs struct {
	Platform         string
	WatchlistIDs     []string
	WindowDays       int
	BenchmarkAccount string
}

type rawIntelWatchlistBenchmarkArgs struct {
	Platform         string   `json:"platform"`
	WatchlistIDs     []string `json:"watchlist_ids"`
	WindowDays       *int     `json:"window_days"`
	BenchmarkAccount string   `json:"benchmark_account"`
}

// ParseIntelWatchlistBenchmarkArgs parses and validates arguments for intel_watchlist_benchmark.
func ParseIntelWatchlistBenchmarkArgs(raw json.RawMessage) (IntelWatchlistBenchmarkArgs, error) {
	var in rawIntelWatchlistBenchmarkArgs
	if err := decodeIntelStrict(raw, &in); err != nil {
		return IntelWatchlistBenchmarkArgs{}, err
	}
	plat, err := validateIntelPlatform(in.Platform, false)
	if err != nil {
		return IntelWatchlistBenchmarkArgs{}, err
	}

	windowDays := 30
	if in.WindowDays != nil {
		switch *in.WindowDays {
		case 7, 30, 90:
			windowDays = *in.WindowDays
		default:
			return IntelWatchlistBenchmarkArgs{}, errs.InvalidArgument("window_days", "window_days must be 7, 30, or 90")
		}
	}

	if len(in.WatchlistIDs) > intelMaxWatchlistIDs {
		return IntelWatchlistBenchmarkArgs{}, errs.InvalidArgument("watchlist_ids", fmt.Sprintf("at most %d watchlist_ids are allowed", intelMaxWatchlistIDs))
	}
	ids := make([]string, 0, len(in.WatchlistIDs))
	for _, id := range in.WatchlistIDs {
		id = strings.TrimSpace(id)
		if id != "" {
			ids = append(ids, id)
		}
	}

	return IntelWatchlistBenchmarkArgs{
		Platform:         plat,
		WatchlistIDs:     ids,
		WindowDays:       windowDays,
		BenchmarkAccount: strings.TrimSpace(in.BenchmarkAccount),
	}, nil
}

// ---- intel_oembed_lookup -------------------------------------------------------------

// IntelOEmbedLookupArgs holds validated arguments for intel_oembed_lookup.
type IntelOEmbedLookupArgs struct {
	URL     string
	Account string
}

type rawIntelOEmbedLookupArgs struct {
	URL     string `json:"url"`
	Account string `json:"account"`
}

// ParseIntelOEmbedLookupArgs parses and validates arguments for intel_oembed_lookup.
// Host allowlist enforcement lives strictly in internal/meta/oembed for R3 compliance.
func ParseIntelOEmbedLookupArgs(raw json.RawMessage) (IntelOEmbedLookupArgs, error) {
	var in rawIntelOEmbedLookupArgs
	if err := decodeIntelStrict(raw, &in); err != nil {
		return IntelOEmbedLookupArgs{}, err
	}
	u := strings.TrimSpace(in.URL)
	if u == "" {
		return IntelOEmbedLookupArgs{}, errs.InvalidArgument("url", "url is required")
	}
	return IntelOEmbedLookupArgs{
		URL:     u,
		Account: strings.TrimSpace(in.Account),
	}, nil
}

// ---- intel_inspiration_manage --------------------------------------------------------

// IntelInspirationManageArgs holds validated arguments for intel_inspiration_manage.
type IntelInspirationManageArgs struct {
	Action         string
	ID             string
	Platform       string
	Account        string
	URL            string
	AuthorUsername string
	Title          string
	Notes          *string
	Tags           []string
	HasTags        bool
	Pinned         *bool
	EnrichOEmbed   bool
}

type rawIntelInspirationManageArgs struct {
	Action         string   `json:"action"`
	ID             string   `json:"id"`
	Platform       string   `json:"platform"`
	Account        string   `json:"account"`
	URL            string   `json:"url"`
	AuthorUsername string   `json:"author_username"`
	Title          string   `json:"title"`
	Notes          *string  `json:"notes"`
	Tags           []string `json:"tags"`
	Pinned         *bool    `json:"pinned"`
	EnrichOEmbed   *bool    `json:"enrich_oembed"`
}

// ParseIntelInspirationManageArgs parses and validates arguments for intel_inspiration_manage.
func ParseIntelInspirationManageArgs(raw json.RawMessage) (IntelInspirationManageArgs, error) {
	var in rawIntelInspirationManageArgs
	if err := decodeIntelStrict(raw, &in); err != nil {
		return IntelInspirationManageArgs{}, err
	}

	action := strings.ToLower(strings.TrimSpace(in.Action))
	switch action {
	case "save", "tag", "delete":
	default:
		return IntelInspirationManageArgs{}, errs.InvalidArgument("action", "action must be one of: save, tag, delete")
	}

	if len(in.Title) > intelMaxTitleLen {
		return IntelInspirationManageArgs{}, errs.InvalidArgument("title", fmt.Sprintf("title must be at most %d characters", intelMaxTitleLen))
	}
	if in.Notes != nil && len(*in.Notes) > intelMaxNotesLen {
		return IntelInspirationManageArgs{}, errs.InvalidArgument("notes", fmt.Sprintf("notes must be at most %d characters", intelMaxNotesLen))
	}
	if len(in.Tags) > intelMaxTags {
		return IntelInspirationManageArgs{}, errs.InvalidArgument("tags", fmt.Sprintf("at most %d tags are allowed", intelMaxTags))
	}

	out := IntelInspirationManageArgs{
		Action:         action,
		ID:             strings.TrimSpace(in.ID),
		Account:        strings.TrimSpace(in.Account),
		URL:            strings.TrimSpace(in.URL),
		AuthorUsername: strings.TrimPrefix(strings.TrimSpace(in.AuthorUsername), "@"),
		Title:          strings.TrimSpace(in.Title),
		Notes:          in.Notes,
		Tags:           in.Tags,
		HasTags:        in.Tags != nil,
		Pinned:         in.Pinned,
	}

	switch action {
	case "save":
		plat, err := validateIntelPlatform(in.Platform, out.URL == "")
		if err != nil {
			return IntelInspirationManageArgs{}, err
		}
		out.Platform = plat
		if out.URL == "" && out.Title == "" && (out.Notes == nil || strings.TrimSpace(*out.Notes) == "") {
			return IntelInspirationManageArgs{}, errs.InvalidArgument("url", "at least one of url, title, or notes is required for save")
		}
		if in.EnrichOEmbed != nil {
			out.EnrichOEmbed = *in.EnrichOEmbed
		} else {
			out.EnrichOEmbed = out.URL != ""
		}
	case "tag", "delete":
		if out.ID == "" {
			return IntelInspirationManageArgs{}, errs.InvalidArgument("id", "id is required for action "+action)
		}
	}
	return out, nil
}

// ---- intel_inspiration_list ----------------------------------------------------------

// IntelInspirationListArgs holds validated arguments for intel_inspiration_list.
type IntelInspirationListArgs struct {
	Platform string
	Tag      string
	Pinned   *bool
	Limit    int
	Cursor   string
	Format   string
}

type rawIntelInspirationListArgs struct {
	Platform string `json:"platform"`
	Tag      string `json:"tag"`
	Pinned   *bool  `json:"pinned"`
	Limit    *int   `json:"limit"`
	Cursor   string `json:"cursor"`
	Format   string `json:"format"`
}

// ParseIntelInspirationListArgs parses and validates arguments for intel_inspiration_list.
func ParseIntelInspirationListArgs(raw json.RawMessage) (IntelInspirationListArgs, error) {
	var in rawIntelInspirationListArgs
	if err := decodeIntelStrict(raw, &in); err != nil {
		return IntelInspirationListArgs{}, err
	}
	plat, err := validateIntelPlatform(in.Platform, false)
	if err != nil {
		return IntelInspirationListArgs{}, err
	}
	limit := intelDefaultListLimit
	if in.Limit != nil {
		if *in.Limit < 1 || *in.Limit > intelMaxListLimit {
			return IntelInspirationListArgs{}, errs.InvalidArgument("limit", fmt.Sprintf("limit must be between 1 and %d", intelMaxListLimit))
		}
		limit = *in.Limit
	}
	format := strings.ToLower(strings.TrimSpace(in.Format))
	if format == "" {
		format = "json"
	}
	if format != "json" && format != "compact" {
		return IntelInspirationListArgs{}, errs.InvalidArgument("format", "format must be json or compact")
	}

	return IntelInspirationListArgs{
		Platform: plat,
		Tag:      strings.TrimSpace(in.Tag),
		Pinned:   in.Pinned,
		Limit:    limit,
		Cursor:   strings.TrimSpace(in.Cursor),
		Format:   format,
	}, nil
}
