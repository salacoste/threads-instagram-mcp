package intel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/netguard"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
)

const (
	byokProviderName        = "http_byok_v1"
	byokProfileLookupPath   = "/v1/profile/lookup"
	byokRecentPostsPath     = "/v1/posts/recent"
	byokTopicSearchPath     = "/v1/topic/search"
	byokUserAgent           = "threads-instagram-mcp-byok/1"
	byokMaxErrorSnippetByte = 256
)

var (
	byokScriptStyleRe = regexp.MustCompile(`(?is)<(script|style)\b[^>]*>.*?</(script|style)>`)
	byokHTMLTagRe     = regexp.MustCompile(`(?s)<[^>]*>`)
)

// BYOKOption customizes an HTTPBYOKProvider (primarily for tests injecting
// custom netguard resolvers or TLS root CAs).
type BYOKOption func(*byokProviderOpts)

type byokProviderOpts struct {
	netguardOpts []netguard.Option
}

// WithBYOKNetguardOptions appends netguard.Option values to the provider's SSRF-guarded HTTP client.
func WithBYOKNetguardOptions(opts ...netguard.Option) BYOKOption {
	return func(o *byokProviderOpts) {
		o.netguardOpts = append(o.netguardOpts, opts...)
	}
}

// HTTPBYOKProvider calls an operator-configured external enrichment service over
// the neutral /v1 JSON HTTP contract using netguard SSRF protection.
//
// Structural Meta-Credential Firewall: HTTPBYOKProvider accepts ONLY a narrow
// BYOKKeyProvider (backed by vault:intel.byok.<principal>) and never imports
// internal/meta or accepts Meta OAuth tokens or account structs.
type HTTPBYOKProvider struct {
	baseURL     *url.URL
	allowHosts  map[string]bool
	client      *http.Client
	keyProvider BYOKKeyProvider
	maxBytes    int64
}

// NewHTTPBYOKProvider validates cfg (failing closed on any missing opt-in, empty
// host allowlist, invalid URL, or remote-mode loopback) and builds an SSRF-guarded
// HTTPBYOKProvider.
func NewHTTPBYOKProvider(cfg BYOKConfig, keyProvider BYOKKeyProvider, opts ...BYOKOption) (*HTTPBYOKProvider, error) {
	if !cfg.Enabled {
		return nil, errs.New(
			errs.CodePolicyViolation,
			"BYOK external enrichment is disabled; pass --enable-intel-byok to opt in",
			errs.WithDetails{"reason": "byok_disabled"},
		)
	}
	if !cfg.Ack {
		return nil, errs.New(
			errs.CodePolicyViolation,
			"BYOK external enrichment requires explicit operator compliance acknowledgement (--intel-byok-ack)",
			errs.WithDetails{"reason": "byok_ack_required"},
		)
	}

	mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	if cfg.AllowLoopback && mode == "remote" {
		return nil, errs.New(
			errs.CodePolicyViolation,
			"--enrichment-provider-allow-loopback is forbidden in remote mode",
			errs.WithDetails{"reason": "loopback_forbidden_remote", "mode": mode},
		)
	}

	allowHosts := normalizeAllowHosts(cfg.AllowHosts)
	if len(allowHosts) == 0 {
		return nil, errs.New(
			errs.CodePolicyViolation,
			"BYOK external enrichment requires a non-empty --enrichment-provider-allow-hosts allowlist",
			errs.WithDetails{"reason": "empty_allow_hosts"},
		)
	}

	rawURL := strings.TrimSpace(cfg.BaseURL)
	if rawURL == "" {
		return nil, errs.New(
			errs.CodePolicyViolation,
			"BYOK external enrichment requires --enrichment-provider-url",
			errs.WithDetails{"reason": "missing_base_url"},
		)
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" || u.Hostname() == "" {
		return nil, errs.New(
			errs.CodeURLBlocked,
			"invalid --enrichment-provider-url",
			errs.WithDetails{"reason": "invalid_url"},
		)
	}
	if u.User != nil {
		return nil, errs.New(
			errs.CodeURLBlocked,
			"enrichment provider URL must not contain embedded credentials",
			errs.WithDetails{"reason": "credentials"},
		)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, errs.New(
			errs.CodeURLBlocked,
			"enrichment provider base URL must not contain query parameters or fragments",
			errs.WithDetails{"reason": "invalid_base_url"},
		)
	}

	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if !allowHosts[host] {
		return nil, errs.New(
			errs.CodeURLBlocked,
			fmt.Sprintf("enrichment provider host %q is not in --enrichment-provider-allow-hosts", host),
			errs.WithDetails{"reason": "host_not_allowed", "host": host},
		)
	}

	scheme := strings.ToLower(u.Scheme)
	loopbackHost := isLoopbackHostname(host)
	allowHTTP := false
	switch scheme {
	case "https":
		// Always allowed (subject to netguard IP checks).
	case "http":
		if !cfg.AllowLoopback || mode == "remote" || !loopbackHost {
			return nil, errs.New(
				errs.CodeURLBlocked,
				"enrichment provider URL must use https:// (http:// is permitted only for loopback sidecars with --enrichment-provider-allow-loopback outside remote mode)",
				errs.WithDetails{"reason": "scheme"},
			)
		}
		allowHTTP = true
	default:
		return nil, errs.New(
			errs.CodeURLBlocked,
			fmt.Sprintf("unsupported enrichment provider scheme %q", u.Scheme),
			errs.WithDetails{"reason": "scheme"},
		)
	}

	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = BYOKDefaultTimeout
	}
	maxBytes := cfg.MaxBytes
	if maxBytes <= 0 || maxBytes > BYOKMaxResponseBytes {
		maxBytes = BYOKMaxResponseBytes
	}

	var o byokProviderOpts
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}

	ngOpts := make([]netguard.Option, 0, len(o.netguardOpts)+1)
	if cfg.AllowLoopback && mode != "remote" {
		ngOpts = append(ngOpts, netguard.WithAllowCIDRs("127.0.0.1/32", "::1/128"))
	}
	ngOpts = append(ngOpts, o.netguardOpts...)

	policy := netguard.Policy{
		AllowHTTP:       allowHTTP,
		MaxRedirects:    0,
		MaxRedirectsSet: true,
		MaxBytes:        maxBytes,
		Timeout:         timeout,
	}
	client := netguard.New(policy, ngOpts...)

	cleanBase := *u
	cleanBase.Path = strings.TrimRight(cleanBase.Path, "/")

	return &HTTPBYOKProvider{
		baseURL:     &cleanBase,
		allowHosts:  allowHosts,
		client:      client,
		keyProvider: keyProvider,
		maxBytes:    maxBytes,
	}, nil
}

// Name returns the stable neutral provider identifier.
func (p *HTTPBYOKProvider) Name() string {
	return byokProviderName
}

// Capabilities reports the neutral /v1 operations supported by HTTPBYOKProvider.
func (p *HTTPBYOKProvider) Capabilities() EnrichmentCapabilities {
	return EnrichmentCapabilities{
		ProfileLookup: true,
		RecentPosts:   true,
		TopicSearch:   true,
		Platforms:     []string{PlatformInstagram, PlatformThreads},
	}
}

type byokProfileLookupReq struct {
	Platform string `json:"platform"`
	Handle   string `json:"handle"`
}

type byokRecentPostsReq struct {
	Platform string `json:"platform"`
	Handle   string `json:"handle"`
	Limit    int    `json:"limit"`
	Cursor   string `json:"cursor,omitempty"`
}

type byokTopicSearchReq struct {
	Platform string `json:"platform"`
	Query    string `json:"query"`
	Limit    int    `json:"limit"`
	Cursor   string `json:"cursor,omitempty"`
}

type rawBYOKProfileResp struct {
	Platform       string   `json:"platform"`
	Handle         string   `json:"handle"`
	ExternalID     string   `json:"external_id"`
	Name           string   `json:"name"`
	Biography      string   `json:"biography"`
	Website        string   `json:"website"`
	ProfilePicURL  string   `json:"profile_picture_url"`
	FollowersCount int      `json:"followers_count"`
	FollowsCount   int      `json:"follows_count"`
	MediaCount     int      `json:"media_count"`
	Verified       bool     `json:"verified"`
	Category       string   `json:"category"`
	EngagementRate *float64 `json:"engagement_rate"`
	CapturedAt     string   `json:"captured_at"`
}

type rawBYOKPost struct {
	ID               string `json:"id"`
	Platform         string `json:"platform"`
	AuthorUsername   string `json:"author_username"`
	MediaType        string `json:"media_type"`
	MediaProductType string `json:"media_product_type"`
	Caption          string `json:"caption"`
	Permalink        string `json:"permalink"`
	Timestamp        string `json:"timestamp"`
	LikeCount        *int   `json:"like_count"`
	CommentsCount    *int   `json:"comments_count"`
	ViewsCount       *int   `json:"views_count"`
	RepliesCount     *int   `json:"replies_count"`
	RepostsCount     *int   `json:"reposts_count"`
	QuotesCount      *int   `json:"quotes_count"`
}

type rawBYOKPostsPageResp struct {
	Platform   string        `json:"platform"`
	Handle     string        `json:"handle"`
	Query      string        `json:"query"`
	Posts      []rawBYOKPost `json:"posts"`
	NextCursor string        `json:"next_cursor"`
}

// LookupProfile calls POST {base_url}/v1/profile/lookup and returns a sanitized,
// untrusted-fenced EnrichedProfile.
func (p *HTTPBYOKProvider) LookupProfile(ctx context.Context, principalID, platform, handle string) (EnrichedProfile, error) {
	plat, err := normalizeBYOKPlatform(platform)
	if err != nil {
		return EnrichedProfile{}, err
	}
	normHandle, err := NormalizeUsername(handle)
	if err != nil {
		return EnrichedProfile{}, err
	}

	var raw rawBYOKProfileResp
	if err := p.doJSON(ctx, principalID, byokProfileLookupPath, byokProfileLookupReq{
		Platform: plat,
		Handle:   normHandle,
	}, &raw); err != nil {
		return EnrichedProfile{}, err
	}

	outHandle := normHandle
	if h := strings.TrimSpace(raw.Handle); h != "" {
		if nh, herr := NormalizeUsername(h); herr == nil {
			outHandle = nh
		}
	}

	out := EnrichedProfile{
		Platform:         plat,
		Handle:           outHandle,
		ExternalID:       sanitizeShortField(raw.ExternalID, 128),
		FollowersCount:   clampNonNegative(raw.FollowersCount),
		FollowsCount:     clampNonNegative(raw.FollowsCount),
		MediaCount:       clampNonNegative(raw.MediaCount),
		Verified:         raw.Verified,
		Category:         sanitizeShortField(raw.Category, 128),
		ProfilePicURL:    sanitizeHTTPURL(raw.ProfilePicURL),
		EngagementRate:   raw.EngagementRate,
		CapturedAt:       parseOptionalRFC3339(raw.CapturedAt),
		Source:           SourceBYOKEnrichment,
		ComplianceNotice: BYOKComplianceNotice,
		Untrusted: EnrichedProfileUntrusted{
			Untrusted: true,
			Source:    SourceBYOKEnrichment,
			Notice:    BYOKUntrustedNotice,
			Name:      sanitizeBYOKText(raw.Name, BYOKMaxNameBytes),
			Biography: sanitizeBYOKText(raw.Biography, BYOKMaxBioBytes),
			Website:   sanitizeBYOKText(raw.Website, BYOKMaxNameBytes),
		},
	}
	return out, nil
}

// ListRecentPosts calls POST {base_url}/v1/posts/recent and returns sanitized,
// untrusted-fenced EnrichedPostsPage.
func (p *HTTPBYOKProvider) ListRecentPosts(ctx context.Context, principalID, platform, handle string, limit int, cursor string) (EnrichedPostsPage, error) {
	plat, err := normalizeBYOKPlatform(platform)
	if err != nil {
		return EnrichedPostsPage{}, err
	}
	normHandle, err := NormalizeUsername(handle)
	if err != nil {
		return EnrichedPostsPage{}, err
	}
	limit = clampBYOKLimit(limit)

	var raw rawBYOKPostsPageResp
	if err := p.doJSON(ctx, principalID, byokRecentPostsPath, byokRecentPostsReq{
		Platform: plat,
		Handle:   normHandle,
		Limit:    limit,
		Cursor:   strings.TrimSpace(cursor),
	}, &raw); err != nil {
		return EnrichedPostsPage{}, err
	}

	return sanitizePostsPage(plat, normHandle, "", raw, limit), nil
}

// SearchTopic calls POST {base_url}/v1/topic/search and returns sanitized,
// untrusted-fenced EnrichedPostsPage.
func (p *HTTPBYOKProvider) SearchTopic(ctx context.Context, principalID, platform, query string, limit int, cursor string) (EnrichedPostsPage, error) {
	plat, err := normalizeBYOKPlatform(platform)
	if err != nil {
		return EnrichedPostsPage{}, err
	}
	q := strings.TrimSpace(query)
	if q == "" {
		return EnrichedPostsPage{}, errs.InvalidArgument("query", "query is required for topic_search")
	}
	limit = clampBYOKLimit(limit)

	var raw rawBYOKPostsPageResp
	if err := p.doJSON(ctx, principalID, byokTopicSearchPath, byokTopicSearchReq{
		Platform: plat,
		Query:    q,
		Limit:    limit,
		Cursor:   strings.TrimSpace(cursor),
	}, &raw); err != nil {
		return EnrichedPostsPage{}, err
	}

	return sanitizePostsPage(plat, "", q, raw, limit), nil
}

func (p *HTTPBYOKProvider) doJSON(ctx context.Context, principalID, endpointPath string, reqBody, dst any) error {
	if p == nil || p.baseURL == nil || p.client == nil {
		return errs.New(errs.CodeUnavailable, "BYOK enrichment provider is not configured")
	}
	host := strings.ToLower(strings.TrimSpace(p.baseURL.Hostname()))
	if !p.allowHosts[host] {
		return errs.New(
			errs.CodeURLBlocked,
			fmt.Sprintf("enrichment provider host %q is not in allowlist", host),
			errs.WithDetails{"reason": "host_not_allowed", "host": host},
		)
	}

	target := *p.baseURL
	target.Path = strings.TrimRight(p.baseURL.Path, "/") + endpointPath

	encoded, err := json.Marshal(reqBody)
	if err != nil {
		return fmt.Errorf("intel/byok: marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), bytes.NewReader(encoded))
	if err != nil {
		return errs.New(errs.CodeURLBlocked, "failed to construct enrichment request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", byokUserAgent)

	if p.keyProvider != nil {
		key, kerr := p.keyProvider(ctx, principalID)
		if kerr != nil {
			return kerr
		}
		key = strings.TrimSpace(key)
		if key != "" {
			obs.DefaultRegistry().Register(key)
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}

	resp, err := p.client.Do(req)
	if err != nil {
		if _, ok := errs.As(err); ok {
			return err
		}
		return errs.New(
			errs.CodeUpstreamError,
			fmt.Sprintf("BYOK enrichment request failed: %s", obs.DefaultRegistry().RedactString(err.Error())),
		)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := netguard.ReadAllBounded(resp.Body, p.maxBytes)
	if err != nil {
		return err
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := sanitizeBYOKText(string(body), byokMaxErrorSnippetByte)
		snippet = obs.DefaultRegistry().RedactString(snippet)
		return errs.New(
			errs.CodeUpstreamError,
			fmt.Sprintf("BYOK enrichment provider returned HTTP %d", resp.StatusCode),
			errs.WithDetails{"status": resp.StatusCode, "snippet": snippet},
		)
	}

	if err := json.Unmarshal(body, dst); err != nil {
		return errs.New(
			errs.CodeUpstreamError,
			"BYOK enrichment provider returned invalid JSON response",
		)
	}
	return nil
}

func sanitizePostsPage(plat, handle, query string, raw rawBYOKPostsPageResp, limit int) EnrichedPostsPage {
	n := len(raw.Posts)
	if limit > 0 && n > limit {
		n = limit
	}
	posts := make([]EnrichedPost, 0, n)
	for i := 0; i < n; i++ {
		rp := raw.Posts[i]
		postPlat := plat
		if ValidPlatform(rp.Platform) {
			postPlat = strings.ToLower(strings.TrimSpace(rp.Platform))
		}
		posts = append(posts, EnrichedPost{
			ID:               sanitizeShortField(rp.ID, 128),
			Platform:         postPlat,
			MediaType:        sanitizeShortField(rp.MediaType, 64),
			MediaProductType: sanitizeShortField(rp.MediaProductType, 64),
			Permalink:        sanitizeHTTPURL(rp.Permalink),
			Timestamp:        parseOptionalRFC3339(rp.Timestamp),
			LikeCount:        rp.LikeCount,
			CommentsCount:    rp.CommentsCount,
			ViewsCount:       rp.ViewsCount,
			RepliesCount:     rp.RepliesCount,
			RepostsCount:     rp.RepostsCount,
			QuotesCount:      rp.QuotesCount,
			Source:           SourceBYOKEnrichment,
			Untrusted: EnrichedPostUntrusted{
				Untrusted:      true,
				Source:         SourceBYOKEnrichment,
				Notice:         BYOKUntrustedNotice,
				AuthorUsername: sanitizeBYOKText(rp.AuthorUsername, BYOKMaxNameBytes),
				Caption:        sanitizeBYOKText(rp.Caption, BYOKMaxCaptionBytes),
			},
		})
	}
	return EnrichedPostsPage{
		Platform:         plat,
		Handle:           handle,
		Query:            query,
		Posts:            posts,
		NextCursor:       sanitizeShortField(raw.NextCursor, 512),
		Source:           SourceBYOKEnrichment,
		ComplianceNotice: BYOKComplianceNotice,
	}
}

func normalizeBYOKPlatform(p string) (string, error) {
	plat := strings.ToLower(strings.TrimSpace(p))
	if !ValidPlatform(plat) {
		return "", errs.InvalidArgument("platform", fmt.Sprintf("unsupported platform %q; allowed: instagram, threads", p))
	}
	return plat, nil
}

func clampBYOKLimit(limit int) int {
	if limit <= 0 {
		return BYOKDefaultLimit
	}
	if limit > BYOKMaxLimit {
		return BYOKMaxLimit
	}
	return limit
}

func clampNonNegative(v int) int {
	if v < 0 {
		return 0
	}
	return v
}

func normalizeAllowHosts(hosts []string) map[string]bool {
	out := make(map[string]bool, len(hosts))
	for _, raw := range hosts {
		for _, part := range strings.Split(raw, ",") {
			h := strings.ToLower(strings.TrimSpace(part))
			if h == "" {
				continue
			}
			// Strip optional brackets around IPv6 literal.
			h = strings.TrimPrefix(h, "[")
			h = strings.TrimSuffix(h, "]")
			if h != "" {
				out[h] = true
			}
		}
	}
	return out
}

func isLoopbackHostname(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" {
		return true
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		return ip.Unmap().IsLoopback()
	}
	return false
}

// sanitizeBYOKText strips HTML tags (including script/style blocks), decodes HTML entities,
// repairs invalid UTF-8, trims whitespace, and caps output to at most maxBytes on a UTF-8 boundary.
func sanitizeBYOKText(raw string, maxBytes int) string {
	if raw == "" {
		return ""
	}
	s := strings.ToValidUTF8(raw, "\uFFFD")
	s = byokScriptStyleRe.ReplaceAllString(s, " ")
	s = byokHTMLTagRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	// Strip any tags that were double-encoded as entities.
	s = byokHTMLTagRe.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)
	return truncateUTF8Bytes(s, maxBytes)
}

func sanitizeShortField(raw string, maxBytes int) string {
	s := strings.TrimSpace(strings.ToValidUTF8(raw, "\uFFFD"))
	return truncateUTF8Bytes(s, maxBytes)
}

func sanitizeHTTPURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return ""
	}
	if u.User != nil || u.Hostname() == "" {
		return ""
	}
	return truncateUTF8Bytes(u.String(), 2048)
}

func parseOptionalRFC3339(raw string) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC()
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC()
	}
	return time.Time{}
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
