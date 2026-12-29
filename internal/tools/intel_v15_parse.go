package tools

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

const (
	intelRadarDefaultPollHours = 24
	intelRadarMinPollHours     = 6
	intelRadarMaxPollHours     = 168
	intelRadarDefaultLimit     = 25
	intelRadarMaxLimit         = 50
	adLibraryDefaultLimit      = 20
	adLibraryMaxLimit          = 50
)

var (
	isoCountryAlpha2Re = regexp.MustCompile(`^[A-Z]{2}$`)
	adLibraryPageIDRe  = regexp.MustCompile(`^[0-9]{1,30}$`)
)

// ---- intel_trend_radar_manage --------------------------------------------------------

// IntelTrendRadarManageArgs holds validated arguments for intel_trend_radar_manage.
type IntelTrendRadarManageArgs struct {
	Action            string
	RadarID           string
	Platform          string
	Kind              string
	Account           string
	Query             string
	SearchMode        string
	PollIntervalHours int
	Status            string
}

type rawIntelTrendRadarManageArgs struct {
	Action            string `json:"action"`
	RadarID           string `json:"radar_id"`
	Platform          string `json:"platform"`
	Kind              string `json:"kind"`
	Account           string `json:"account"`
	Query             string `json:"query"`
	SearchMode        string `json:"search_mode"`
	PollIntervalHours *int   `json:"poll_interval_hours"`
	Status            string `json:"status"`
}

// ParseIntelTrendRadarManageArgs parses and validates arguments for intel_trend_radar_manage.
func ParseIntelTrendRadarManageArgs(raw json.RawMessage) (IntelTrendRadarManageArgs, error) {
	var in rawIntelTrendRadarManageArgs
	if err := decodeIntelStrict(raw, &in); err != nil {
		return IntelTrendRadarManageArgs{}, err
	}

	action := strings.ToLower(strings.TrimSpace(in.Action))
	switch action {
	case "add", "pause", "resume", "remove", "list":
	default:
		return IntelTrendRadarManageArgs{}, errs.InvalidArgument("action", "action must be one of: add, pause, resume, remove, list")
	}

	out := IntelTrendRadarManageArgs{
		Action:            action,
		RadarID:           strings.TrimSpace(in.RadarID),
		Account:           strings.TrimSpace(in.Account),
		SearchMode:        "top",
		PollIntervalHours: intelRadarDefaultPollHours,
	}

	switch action {
	case "add":
		plat, err := validateIntelPlatform(in.Platform, false)
		if err != nil {
			return IntelTrendRadarManageArgs{}, err
		}
		kind := strings.ToLower(strings.TrimSpace(in.Kind))
		if kind == "" {
			switch plat {
			case "instagram":
				kind = "ig_hashtag"
			case "threads":
				kind = "threads_keyword"
			}
		}
		if plat == "" {
			switch kind {
			case "ig_hashtag":
				plat = "instagram"
			case "threads_keyword":
				plat = "threads"
			}
		}
		if plat == "" {
			return IntelTrendRadarManageArgs{}, errs.InvalidArgument("platform", "platform (instagram or threads) or kind (ig_hashtag or threads_keyword) is required")
		}
		if plat == "instagram" && kind != "ig_hashtag" {
			return IntelTrendRadarManageArgs{}, errs.InvalidArgument("kind", "instagram radars must use kind=ig_hashtag")
		}
		if plat == "threads" && kind != "threads_keyword" {
			return IntelTrendRadarManageArgs{}, errs.InvalidArgument("kind", "threads radars must use kind=threads_keyword")
		}
		out.Platform = plat
		out.Kind = kind

		if kind == "ig_hashtag" {
			normTag, err := NormalizeIGHashtag(strings.TrimSpace(in.Query))
			if err != nil {
				return IntelTrendRadarManageArgs{}, errs.InvalidArgument("query", err.Error())
			}
			out.Query = normTag
		} else {
			if !utf8.ValidString(in.Query) {
				return IntelTrendRadarManageArgs{}, errs.InvalidArgument("query", "query must be valid UTF-8")
			}
			q := norm.NFC.String(strings.Join(strings.Fields(strings.TrimSpace(in.Query)), " "))
			if q == "" {
				return IntelTrendRadarManageArgs{}, errs.InvalidArgument("query", "query is required")
			}
			if utf8.RuneCountInString(q) > MaxIGHashtagRunes {
				return IntelTrendRadarManageArgs{}, errs.InvalidArgument("query", fmt.Sprintf("query exceeds maximum length of %d characters", MaxIGHashtagRunes))
			}
			out.Query = q
		}

		if sm := strings.ToLower(strings.TrimSpace(in.SearchMode)); sm != "" {
			if sm != "top" && sm != "recent" {
				return IntelTrendRadarManageArgs{}, errs.InvalidArgument("search_mode", "search_mode must be top or recent")
			}
			out.SearchMode = sm
		}
		if in.PollIntervalHours != nil {
			if *in.PollIntervalHours < intelRadarMinPollHours || *in.PollIntervalHours > intelRadarMaxPollHours {
				return IntelTrendRadarManageArgs{}, errs.InvalidArgument("poll_interval_hours", fmt.Sprintf("poll_interval_hours must be between %d and %d", intelRadarMinPollHours, intelRadarMaxPollHours))
			}
			out.PollIntervalHours = *in.PollIntervalHours
		}

	case "pause", "resume", "remove":
		if out.RadarID == "" {
			return IntelTrendRadarManageArgs{}, errs.InvalidArgument("radar_id", "radar_id is required for action "+action)
		}

	case "list":
		plat, err := validateIntelPlatform(in.Platform, false)
		if err != nil {
			return IntelTrendRadarManageArgs{}, err
		}
		out.Platform = plat
		if kind := strings.ToLower(strings.TrimSpace(in.Kind)); kind != "" {
			if kind != "ig_hashtag" && kind != "threads_keyword" {
				return IntelTrendRadarManageArgs{}, errs.InvalidArgument("kind", "kind must be ig_hashtag or threads_keyword")
			}
			out.Kind = kind
		}
		if st := strings.ToLower(strings.TrimSpace(in.Status)); st != "" {
			if st != "active" && st != "paused" {
				return IntelTrendRadarManageArgs{}, errs.InvalidArgument("status", "status must be active or paused")
			}
			out.Status = st
		}
	}

	return out, nil
}

// ---- intel_trend_radar ---------------------------------------------------------------

// IntelTrendRadarArgs holds validated arguments for intel_trend_radar.
type IntelTrendRadarArgs struct {
	RadarID string
	Refresh bool
	Limit   int
	Format  string
}

type rawIntelTrendRadarArgs struct {
	RadarID string `json:"radar_id"`
	Refresh bool   `json:"refresh"`
	Limit   *int   `json:"limit"`
	Format  string `json:"format"`
}

// ParseIntelTrendRadarArgs parses and validates arguments for intel_trend_radar.
func ParseIntelTrendRadarArgs(raw json.RawMessage) (IntelTrendRadarArgs, error) {
	var in rawIntelTrendRadarArgs
	if err := decodeIntelStrict(raw, &in); err != nil {
		return IntelTrendRadarArgs{}, err
	}

	limit := intelRadarDefaultLimit
	if in.Limit != nil {
		if *in.Limit < 1 || *in.Limit > intelRadarMaxLimit {
			return IntelTrendRadarArgs{}, errs.InvalidArgument("limit", fmt.Sprintf("limit must be between 1 and %d", intelRadarMaxLimit))
		}
		limit = *in.Limit
	}

	format := strings.ToLower(strings.TrimSpace(in.Format))
	if format == "" {
		format = "json"
	}
	if format != "json" && format != "compact" {
		return IntelTrendRadarArgs{}, errs.InvalidArgument("format", "format must be json or compact")
	}

	return IntelTrendRadarArgs{
		RadarID: strings.TrimSpace(in.RadarID),
		Refresh: in.Refresh,
		Limit:   limit,
		Format:  format,
	}, nil
}

// ---- meta_ad_library_search ----------------------------------------------------------

// MetaAdLibrarySearchArgs holds validated arguments for meta_ad_library_search.
type MetaAdLibrarySearchArgs struct {
	AdReachedCountries []string
	SearchTerms        string
	SearchPageIDs      []string
	AdType             string
	AdActiveStatus     string
	PublisherPlatforms []string
	MediaType          string
	AdDeliveryDateMin  string
	AdDeliveryDateMax  string
	Limit              int
	Cursor             string
	Account            string
	Format             string
}

type rawMetaAdLibrarySearchArgs struct {
	AdReachedCountries []string `json:"ad_reached_countries"`
	SearchTerms        string   `json:"search_terms"`
	SearchPageIDs      []string `json:"search_page_ids"`
	AdType             string   `json:"ad_type"`
	AdActiveStatus     string   `json:"ad_active_status"`
	PublisherPlatforms []string `json:"publisher_platforms"`
	MediaType          string   `json:"media_type"`
	AdDeliveryDateMin  string   `json:"ad_delivery_date_min"`
	AdDeliveryDateMax  string   `json:"ad_delivery_date_max"`
	Limit              *int     `json:"limit"`
	Cursor             string   `json:"cursor"`
	Account            string   `json:"account"`
	Format             string   `json:"format"`
}

// ParseMetaAdLibrarySearchArgs parses and validates arguments for meta_ad_library_search,
// enforcing ISO 3166-1 alpha-2 country codes, valid enums, YYYY-MM-DD dates, and 1..50 limit.
func ParseMetaAdLibrarySearchArgs(raw json.RawMessage) (MetaAdLibrarySearchArgs, error) {
	var in rawMetaAdLibrarySearchArgs
	if err := decodeIntelStrict(raw, &in); err != nil {
		return MetaAdLibrarySearchArgs{}, err
	}

	if len(in.AdReachedCountries) == 0 {
		return MetaAdLibrarySearchArgs{}, errs.InvalidArgument("ad_reached_countries", "ad_reached_countries is required (at least one ISO 3166-1 alpha-2 country code, e.g. [\"US\"])")
	}
	countries := make([]string, 0, len(in.AdReachedCountries))
	seenCountry := make(map[string]bool, len(in.AdReachedCountries))
	for _, rawCC := range in.AdReachedCountries {
		cc := strings.ToUpper(strings.TrimSpace(rawCC))
		if !isoCountryAlpha2Re.MatchString(cc) {
			return MetaAdLibrarySearchArgs{}, errs.InvalidArgument("ad_reached_countries", fmt.Sprintf("invalid ISO 3166-1 alpha-2 country code %q", rawCC))
		}
		if !seenCountry[cc] {
			seenCountry[cc] = true
			countries = append(countries, cc)
		}
	}

	pageIDs := make([]string, 0, len(in.SearchPageIDs))
	for _, rawID := range in.SearchPageIDs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if !adLibraryPageIDRe.MatchString(id) {
			return MetaAdLibrarySearchArgs{}, errs.InvalidArgument("search_page_ids", fmt.Sprintf("invalid page id %q (expected numeric Meta page ID)", rawID))
		}
		pageIDs = append(pageIDs, id)
	}

	adType := strings.ToUpper(strings.TrimSpace(in.AdType))
	if adType == "" {
		adType = "ALL"
	}
	switch adType {
	case "ALL", "POLITICAL_AND_ISSUE_ADS", "HOUSING_ADS", "EMPLOYMENT_ADS", "CREDIT_ADS":
	default:
		return MetaAdLibrarySearchArgs{}, errs.InvalidArgument("ad_type", fmt.Sprintf("unsupported ad_type %q", in.AdType))
	}

	activeStatus := strings.ToUpper(strings.TrimSpace(in.AdActiveStatus))
	if activeStatus == "" {
		activeStatus = "ACTIVE"
	}
	switch activeStatus {
	case "ACTIVE", "INACTIVE", "ALL":
	default:
		return MetaAdLibrarySearchArgs{}, errs.InvalidArgument("ad_active_status", fmt.Sprintf("unsupported ad_active_status %q", in.AdActiveStatus))
	}

	platforms := make([]string, 0, len(in.PublisherPlatforms))
	seenPlat := make(map[string]bool, len(in.PublisherPlatforms))
	for _, rawP := range in.PublisherPlatforms {
		p := strings.ToUpper(strings.TrimSpace(rawP))
		switch p {
		case "INSTAGRAM", "FACEBOOK", "THREADS", "AUDIENCE_NETWORK", "MESSENGER":
		default:
			return MetaAdLibrarySearchArgs{}, errs.InvalidArgument("publisher_platforms", fmt.Sprintf("unsupported publisher_platform %q", rawP))
		}
		if !seenPlat[p] {
			seenPlat[p] = true
			platforms = append(platforms, p)
		}
	}

	mediaType := strings.ToUpper(strings.TrimSpace(in.MediaType))
	if mediaType != "" {
		switch mediaType {
		case "ALL", "IMAGE", "VIDEO", "MEME", "NONE":
		default:
			return MetaAdLibrarySearchArgs{}, errs.InvalidArgument("media_type", fmt.Sprintf("unsupported media_type %q", in.MediaType))
		}
	}

	dateMin := strings.TrimSpace(in.AdDeliveryDateMin)
	if dateMin != "" {
		if _, err := time.Parse("2006-01-02", dateMin); err != nil {
			return MetaAdLibrarySearchArgs{}, errs.InvalidArgument("ad_delivery_date_min", "ad_delivery_date_min must be YYYY-MM-DD")
		}
	}
	dateMax := strings.TrimSpace(in.AdDeliveryDateMax)
	if dateMax != "" {
		if _, err := time.Parse("2006-01-02", dateMax); err != nil {
			return MetaAdLibrarySearchArgs{}, errs.InvalidArgument("ad_delivery_date_max", "ad_delivery_date_max must be YYYY-MM-DD")
		}
	}

	limit := adLibraryDefaultLimit
	if in.Limit != nil {
		if *in.Limit < 1 || *in.Limit > adLibraryMaxLimit {
			return MetaAdLibrarySearchArgs{}, errs.InvalidArgument("limit", fmt.Sprintf("limit must be between 1 and %d", adLibraryMaxLimit))
		}
		limit = *in.Limit
	}

	format := strings.ToLower(strings.TrimSpace(in.Format))
	if format == "" {
		format = "json"
	}
	if format != "json" && format != "compact" {
		return MetaAdLibrarySearchArgs{}, errs.InvalidArgument("format", "format must be json or compact")
	}

	return MetaAdLibrarySearchArgs{
		AdReachedCountries: countries,
		SearchTerms:        strings.TrimSpace(in.SearchTerms),
		SearchPageIDs:      pageIDs,
		AdType:             adType,
		AdActiveStatus:     activeStatus,
		PublisherPlatforms: platforms,
		MediaType:          mediaType,
		AdDeliveryDateMin:  dateMin,
		AdDeliveryDateMax:  dateMax,
		Limit:              limit,
		Cursor:             strings.TrimSpace(in.Cursor),
		Account:            strings.TrimSpace(in.Account),
		Format:             format,
	}, nil
}

// ---- intel_quota_status --------------------------------------------------------------

// IntelQuotaStatusArgs holds validated arguments for intel_quota_status.
type IntelQuotaStatusArgs struct {
	Account        string
	IGAccount      string
	ThreadsAccount string
}

type rawIntelQuotaStatusArgs struct {
	Account        string `json:"account"`
	IGAccount      string `json:"ig_account"`
	ThreadsAccount string `json:"threads_account"`
}

// ParseIntelQuotaStatusArgs parses and validates arguments for intel_quota_status.
func ParseIntelQuotaStatusArgs(raw json.RawMessage) (IntelQuotaStatusArgs, error) {
	var in rawIntelQuotaStatusArgs
	if err := decodeIntelStrict(raw, &in); err != nil {
		return IntelQuotaStatusArgs{}, err
	}
	return IntelQuotaStatusArgs{
		Account:        strings.TrimSpace(in.Account),
		IGAccount:      strings.TrimSpace(in.IGAccount),
		ThreadsAccount: strings.TrimSpace(in.ThreadsAccount),
	}, nil
}
