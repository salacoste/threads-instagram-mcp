package adlibrary

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/graph"
)

const (
	// DefaultBaseURL is the allowlisted Facebook Graph base URL for ads_archive (R3).
	DefaultBaseURL = "https://graph.facebook.com"
	// DefaultVersion is the pinned Facebook Graph API version for ads_archive.
	DefaultVersion = "v22.0"

	adsArchiveEndpoint = "ads_archive"
	adsArchiveFields   = "id,page_id,page_name,bylines,ad_creation_time,ad_delivery_start_time,ad_delivery_stop_time,ad_snapshot_url,ad_creative_bodies,ad_creative_link_captions,ad_creative_link_descriptions,ad_creative_link_titles,publisher_platforms,languages,eu_total_reach,impressions,spend,currency,age_country_gender_reach_breakdown"
)

// Client searches Meta's official Ad Library API.
type Client interface {
	Search(ctx context.Context, token string, req SearchRequest) (AdArchiveResponse, error)
}

// HTTPClient calls GET https://graph.facebook.com/v22.0/ads_archive over *graph.Client.
type HTTPClient struct {
	Graph *graph.Client
	Clock clock.Clock
}

var _ Client = (*HTTPClient)(nil)

// New constructs an HTTPClient backed by g and clk.
func New(g *graph.Client, clk clock.Clock) *HTTPClient {
	if clk == nil {
		clk = clock.Real{}
	}
	return &HTTPClient{
		Graph: g,
		Clock: clk,
	}
}

// NewFromDoer constructs an HTTPClient pointing at the allowlisted Facebook Graph v22.0 endpoint.
func NewFromDoer(doer graph.Doer, clk clock.Clock) *HTTPClient {
	if clk == nil {
		clk = clock.Real{}
	}
	return &HTTPClient{
		Graph: &graph.Client{
			Doer:    doer,
			BaseURL: DefaultBaseURL,
			Version: DefaultVersion,
			Clock:   clk,
		},
		Clock: clk,
	}
}

func (c *HTTPClient) now() time.Time {
	if c != nil && c.Clock != nil {
		return c.Clock.Now().UTC()
	}
	return time.Now().UTC()
}

// Search queries GET /{version}/ads_archive and returns sanitized, token-stripped AdCreatives.
func (c *HTTPClient) Search(ctx context.Context, token string, req SearchRequest) (AdArchiveResponse, error) {
	if c == nil || c.Graph == nil {
		return AdArchiveResponse{}, errs.New(errs.CodeUnavailable, "ad library client is not configured")
	}
	if strings.TrimSpace(token) == "" {
		return AdArchiveResponse{}, errs.New(
			errs.CodeReauthRequired,
			"Meta Ad Library access token is not configured",
			errs.WithHint("Configure a token via 'threads-instagram-mcp intel ad-library set-token --token-stdin' or connect an Instagram fb_login_page/unified account."),
		)
	}
	if len(req.AdReachedCountries) == 0 {
		return AdArchiveResponse{}, errs.InvalidArgument("ad_reached_countries", "at least one ISO 3166-1 alpha-2 country code is required")
	}

	limit := req.Limit
	if limit <= 0 {
		limit = DefaultLimit
	}
	if limit > MaxLimit {
		return AdArchiveResponse{}, errs.InvalidArgument("limit", fmt.Sprintf("limit must be between 1 and %d", MaxLimit))
	}

	q := url.Values{}
	q.Set("fields", adsArchiveFields)
	q.Set("limit", strconv.Itoa(limit))

	countriesJSON, err := json.Marshal(req.AdReachedCountries)
	if err != nil {
		return AdArchiveResponse{}, errs.InvalidArgument("ad_reached_countries", fmt.Sprintf("marshal countries: %v", err))
	}
	q.Set("ad_reached_countries", string(countriesJSON))

	if st := strings.TrimSpace(req.SearchTerms); st != "" {
		q.Set("search_terms", st)
	}
	if len(req.SearchPageIDs) > 0 {
		pageIDsJSON, err := json.Marshal(req.SearchPageIDs)
		if err != nil {
			return AdArchiveResponse{}, errs.InvalidArgument("search_page_ids", fmt.Sprintf("marshal page ids: %v", err))
		}
		q.Set("search_page_ids", string(pageIDsJSON))
	}

	adType := strings.ToUpper(strings.TrimSpace(req.AdType))
	if adType == "" {
		adType = "ALL"
	}
	q.Set("ad_type", adType)

	activeStatus := strings.ToUpper(strings.TrimSpace(req.AdActiveStatus))
	if activeStatus == "" {
		activeStatus = "ACTIVE"
	}
	q.Set("ad_active_status", activeStatus)

	if len(req.PublisherPlatforms) > 0 {
		platsJSON, err := json.Marshal(req.PublisherPlatforms)
		if err != nil {
			return AdArchiveResponse{}, errs.InvalidArgument("publisher_platforms", fmt.Sprintf("marshal publisher_platforms: %v", err))
		}
		q.Set("publisher_platforms", string(platsJSON))
	}
	if mt := strings.ToUpper(strings.TrimSpace(req.MediaType)); mt != "" {
		q.Set("media_type", mt)
	}
	if minD := strings.TrimSpace(req.AdDeliveryDateMin); minD != "" {
		q.Set("ad_delivery_date_min", minD)
	}
	if maxD := strings.TrimSpace(req.AdDeliveryDateMax); maxD != "" {
		q.Set("ad_delivery_date_max", maxD)
	}
	if cur := strings.TrimSpace(req.Cursor); cur != "" {
		q.Set("after", cur)
	}

	var wire wireAdsArchiveResponse
	if err := c.Graph.Get(ctx, adsArchiveEndpoint, token, q, &wire); err != nil {
		return AdArchiveResponse{}, err
	}

	return decodeAdsArchive(wire, c.now()), nil
}

type wireAdsArchiveResponse struct {
	Data   []wireAdCreative `json:"data"`
	Paging *wirePaging      `json:"paging,omitempty"`
}

type wirePaging struct {
	Cursors *wireCursors `json:"cursors,omitempty"`
	// Next is intentionally ignored and never copied to AdArchiveResponse.
	Next string `json:"next,omitempty"`
}

type wireCursors struct {
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

type wireAdCreative struct {
	ID                             string                  `json:"id"`
	PageID                         string                  `json:"page_id,omitempty"`
	PageName                       string                  `json:"page_name,omitempty"`
	Bylines                        string                  `json:"bylines,omitempty"`
	AdCreationTime                 string                  `json:"ad_creation_time,omitempty"`
	AdDeliveryStartTime            string                  `json:"ad_delivery_start_time,omitempty"`
	AdDeliveryStopTime             string                  `json:"ad_delivery_stop_time,omitempty"`
	AdSnapshotURL                  string                  `json:"ad_snapshot_url,omitempty"`
	AdCreativeBodies               []string                `json:"ad_creative_bodies,omitempty"`
	AdCreativeLinkCaptions         []string                `json:"ad_creative_link_captions,omitempty"`
	AdCreativeLinkDescriptions     []string                `json:"ad_creative_link_descriptions,omitempty"`
	AdCreativeLinkTitles           []string                `json:"ad_creative_link_titles,omitempty"`
	PublisherPlatforms             []string                `json:"publisher_platforms,omitempty"`
	Languages                      []string                `json:"languages,omitempty"`
	EUTotalReach                   *int64                  `json:"eu_total_reach,omitempty"`
	Impressions                    *NumericRange           `json:"impressions,omitempty"`
	Spend                          *NumericRange           `json:"spend,omitempty"`
	Currency                       string                  `json:"currency,omitempty"`
	AgeCountryGenderReachBreakdown []CountryReachBreakdown `json:"age_country_gender_reach_breakdown,omitempty"`
}

// decodeAdsArchive transforms Meta's wire payload into a sanitized AdArchiveResponse:
//   - Strips access_token and appsecret_proof query parameters from every ad_snapshot_url (NFR-35-2).
//   - Extracts only the opaque paging.cursors.after cursor (never exposes paging.next).
//   - Computes days_active = now - ad_delivery_start_time and longevity_tier.
//   - Always attaches CoverageDisclaimer.
func decodeAdsArchive(wire wireAdsArchiveResponse, now time.Time) AdArchiveResponse {
	ads := make([]AdCreative, 0, len(wire.Data))
	for _, w := range wire.Data {
		daysActive := computeDaysActive(w.AdDeliveryStartTime, now)
		ads = append(ads, AdCreative{
			ID:                             strings.TrimSpace(w.ID),
			PageID:                         strings.TrimSpace(w.PageID),
			PageName:                       w.PageName,
			Bylines:                        w.Bylines,
			AdCreationTime:                 strings.TrimSpace(w.AdCreationTime),
			AdDeliveryStartTime:            strings.TrimSpace(w.AdDeliveryStartTime),
			AdDeliveryStopTime:             strings.TrimSpace(w.AdDeliveryStopTime),
			DaysActive:                     daysActive,
			LongevityTier:                  longevityTier(daysActive),
			AdSnapshotURL:                  sanitizeSnapshotURL(w.AdSnapshotURL),
			AdCreativeBodies:               w.AdCreativeBodies,
			AdCreativeLinkCaptions:         w.AdCreativeLinkCaptions,
			AdCreativeLinkDescriptions:     w.AdCreativeLinkDescriptions,
			AdCreativeLinkTitles:           w.AdCreativeLinkTitles,
			PublisherPlatforms:             w.PublisherPlatforms,
			Languages:                      w.Languages,
			EUTotalReach:                   w.EUTotalReach,
			Impressions:                    w.Impressions,
			Spend:                          w.Spend,
			Currency:                       strings.TrimSpace(w.Currency),
			AgeCountryGenderReachBreakdown: w.AgeCountryGenderReachBreakdown,
		})
	}

	var nextCursor string
	if wire.Paging != nil && wire.Paging.Cursors != nil {
		nextCursor = strings.TrimSpace(wire.Paging.Cursors.After)
	}

	return AdArchiveResponse{
		Ads:                ads,
		NextCursor:         nextCursor,
		CoverageDisclaimer: CoverageDisclaimer,
	}
}

// sanitizeSnapshotURL removes access_token and appsecret_proof query parameters
// (case-insensitively) from Meta's ad_snapshot_url so secrets never leak to callers,
// logs, or storage (NFR-35-2). Returns "" if raw cannot be parsed as a URL.
func sanitizeSnapshotURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	if u.RawQuery != "" {
		q := u.Query()
		for k := range q {
			if strings.EqualFold(k, "access_token") || strings.EqualFold(k, "appsecret_proof") {
				q.Del(k)
			}
		}
		u.RawQuery = q.Encode()
	}
	return u.String()
}

func computeDaysActive(startStr string, now time.Time) int {
	startStr = strings.TrimSpace(startStr)
	if startStr == "" {
		return 0
	}
	var (
		start time.Time
		err   error
	)
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05-0700",
		"2006-01-02",
	} {
		start, err = time.Parse(layout, startStr)
		if err == nil {
			break
		}
	}
	if err != nil {
		return 0
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	diff := now.UTC().Sub(start.UTC())
	if diff <= 0 {
		return 0
	}
	return int(diff / (24 * time.Hour))
}

func longevityTier(days int) string {
	switch {
	case days >= 90:
		return "90d+"
	case days >= 60:
		return "60d+"
	case days >= 30:
		return "30d+"
	default:
		return "<30d"
	}
}
