package metafake

import "strings"

const (
	// EndpointAdLibraryArchive is the metafake endpoint key for GET /{v}/ads_archive.
	EndpointAdLibraryArchive = "adlibrary_ads_archive"
)

func init() {
	igHandlers[EndpointAdLibraryArchive] = handleAdLibraryArchive
}

// handleAdLibraryArchive serves GET /v22.0/ads_archive with deterministic fixtures,
// including ad-injection-creative (containing access_token=SECRET_LEAK in ad_snapshot_url
// and </untrusted-content> prompt-injection text in ad_creative_bodies).
func handleAdLibraryArchive(x *exchange) response {
	if strings.TrimSpace(x.params.Get("ad_reached_countries")) == "" {
		return x.fail("error_invalid_param")
	}
	terms := strings.ToLower(strings.TrimSpace(x.params.Get("search_terms")))
	pageIDs := strings.ToLower(strings.TrimSpace(x.params.Get("search_page_ids")))
	if strings.Contains(terms, "injection") ||
		strings.Contains(terms, "ad-injection-creative") ||
		strings.Contains(pageIDs, "109876543210099") {
		return x.ok(x.tmpl("adlibrary/ad_injection_creative"))
	}
	return x.ok(x.tmpl("adlibrary/search_ok"))
}
