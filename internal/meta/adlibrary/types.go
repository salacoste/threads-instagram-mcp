// Package adlibrary implements an official Meta Ad Library API client
// calling GET https://graph.facebook.com/v22.0/ads_archive over *graph.Client
// (EPIC-35 / STORY-35-02 / FR-326).
package adlibrary

const (
	// CoverageDisclaimer is attached to every AdArchiveResponse per FR-326.
	CoverageDisclaimer = "Meta Ad Library API coverage varies by region and ad category: commercial ad reach, demographic breakdowns, and targeting details outside EU/UK DSA jurisdictions may be incomplete or omitted under Meta policy."

	// DefaultLimit is the default page size for ads_archive searches.
	DefaultLimit = 20
	// MaxLimit is the maximum page size for ads_archive searches.
	MaxLimit = 50
)

// SearchRequest specifies query parameters for GET /v22.0/ads_archive.
type SearchRequest struct {
	AdReachedCountries []string
	SearchTerms        string
	SearchPageIDs      []string
	AdType             string // ALL | POLITICAL_AND_ISSUE_ADS | HOUSING_ADS | EMPLOYMENT_ADS | CREDIT_ADS
	AdActiveStatus     string // ACTIVE | INACTIVE | ALL
	PublisherPlatforms []string
	MediaType          string // ALL | IMAGE | VIDEO | MEME | NONE
	AdDeliveryDateMin  string // YYYY-MM-DD
	AdDeliveryDateMax  string // YYYY-MM-DD
	Limit              int    // 1..50 (default 20)
	Cursor             string // opaque after cursor only
}

// NumericRange represents a Meta Ad Library lower/upper bound object (impressions or spend).
type NumericRange struct {
	LowerBound string `json:"lower_bound,omitempty"`
	UpperBound string `json:"upper_bound,omitempty"`
}

// AgeGenderBreakdown represents one age/gender reach bucket inside an EU/UK DSA breakdown.
type AgeGenderBreakdown struct {
	AgeRange string `json:"age_range,omitempty"`
	Male     int64  `json:"male,omitempty"`
	Female   int64  `json:"female,omitempty"`
	Unknown  int64  `json:"unknown,omitempty"`
}

// CountryReachBreakdown represents per-country age/gender reach transparency data (EU/UK DSA).
type CountryReachBreakdown struct {
	Country             string               `json:"country,omitempty"`
	AgeGenderBreakdowns []AgeGenderBreakdown `json:"age_gender_breakdowns,omitempty"`
}

// AdCreative is one decoded Meta Ad Library entry with token-stripped snapshot URL
// and derived creative longevity (days_active).
type AdCreative struct {
	ID                             string                  `json:"id"`
	PageID                         string                  `json:"page_id,omitempty"`
	PageName                       string                  `json:"page_name,omitempty"`
	Bylines                        string                  `json:"bylines,omitempty"`
	AdCreationTime                 string                  `json:"ad_creation_time,omitempty"`
	AdDeliveryStartTime            string                  `json:"ad_delivery_start_time,omitempty"`
	AdDeliveryStopTime             string                  `json:"ad_delivery_stop_time,omitempty"`
	DaysActive                     int                     `json:"days_active"`
	LongevityTier                  string                  `json:"longevity_tier,omitempty"`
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

// AdArchiveResponse is the sanitized response returned by Client.Search.
// paging.next is intentionally never exposed; only the opaque NextCursor (after) is returned.
type AdArchiveResponse struct {
	Ads                []AdCreative `json:"ads"`
	NextCursor         string       `json:"next_cursor,omitempty"`
	CoverageDisclaimer string       `json:"coverage_disclaimer"`
}
