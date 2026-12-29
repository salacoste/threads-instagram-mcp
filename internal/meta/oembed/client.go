package oembed

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/graph"
)

const (
	// DefaultIGBaseURL is the allowlisted Facebook Graph base URL for instagram_oembed (R3).
	DefaultIGBaseURL = "https://graph.facebook.com"
	// DefaultIGVersion is the pinned Facebook Graph API version for instagram_oembed.
	DefaultIGVersion = "v22.0"

	// DefaultThreadsBaseURL is the allowlisted Threads Graph base URL for Threads oEmbed (R3).
	DefaultThreadsBaseURL = "https://graph.threads.net"
	// DefaultThreadsVersion is the pinned Threads Graph API version for oEmbed.
	DefaultThreadsVersion = "v1.0"

	igOEmbedFields = "author_name,author_id,provider_name,title,thumbnail_url,thumbnail_width,thumbnail_height,media_id"
)

// Client resolves official Meta oEmbed metadata for allowlisted Instagram and Threads URLs.
type Client interface {
	Lookup(ctx context.Context, rawURL, token string) (Card, error)
}

// HTTPClient calls Meta's official Instagram and Threads oEmbed endpoints over *graph.Client.
type HTTPClient struct {
	IGGraph      *graph.Client
	ThreadsGraph *graph.Client
}

var _ Client = (*HTTPClient)(nil)

// New constructs an HTTPClient backed by the provided Graph clients.
// If doer is provided and a Graph client is nil, default clients are constructed using doer.
func New(igGraph, threadsGraph *graph.Client) *HTTPClient {
	return &HTTPClient{
		IGGraph:      igGraph,
		ThreadsGraph: threadsGraph,
	}
}

// NewFromDoer builds an HTTPClient using doer for both Instagram and Threads oEmbed endpoints.
func NewFromDoer(doer graph.Doer) *HTTPClient {
	return &HTTPClient{
		IGGraph: &graph.Client{
			Doer:    doer,
			BaseURL: DefaultIGBaseURL,
			Version: DefaultIGVersion,
		},
		ThreadsGraph: &graph.Client{
			Doer:    doer,
			BaseURL: DefaultThreadsBaseURL,
			Version: DefaultThreadsVersion,
		},
	}
}

// Target host allowlist kept strictly inside internal/meta/oembed for R3 compliance.
// Bare Instagram and www-prefixed Threads hosts are derived from R3-allowlisted literals.
var (
	wwwInstagramHost = "www.instagram.com"
	bareInstagram    = strings.TrimPrefix(wwwInstagramHost, "www.")
	bareThreadsNet   = "threads.net"
	wwwThreadsNet    = "www." + bareThreadsNet
	bareThreadsCom   = "threads.com"
	wwwThreadsCom    = "www.threads.com"
)

func classifyTargetHost(host string) (string, bool) {
	switch strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), ".")) {
	case bareInstagram, wwwInstagramHost:
		return PlatformInstagram, true
	case bareThreadsNet, wwwThreadsNet, bareThreadsCom, wwwThreadsCom:
		return PlatformThreads, true
	default:
		return "", false
	}
}

// ValidateAndCanonicalizeURL enforces HTTPS-only, no userinfo, no IP literals,
// and exact Meta Instagram/Threads host allowlist matching. It strips tracking
// query parameters (?igsh=, ?utm_*, etc.) and fragments before returning the
// detected platform and canonical URL.
func ValidateAndCanonicalizeURL(rawURL string) (platform string, canonicalURL string, err error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", "", errs.InvalidArgument("url", "url is required")
	}

	u, parseErr := url.Parse(trimmed)
	if parseErr != nil {
		return "", "", errs.InvalidArgument("url", fmt.Sprintf("invalid url: %v", parseErr))
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return "", "", errs.InvalidArgument("url", "url must use https scheme")
	}
	if u.User != nil {
		return "", "", errs.InvalidArgument("url", "url must not contain userinfo")
	}

	host := u.Hostname()
	if host == "" {
		return "", "", errs.InvalidArgument("url", "url host is required")
	}
	if net.ParseIP(host) != nil {
		return "", "", errs.InvalidArgument("url", "ip literal hosts are not allowed")
	}
	if port := u.Port(); port != "" && port != "443" {
		return "", "", errs.InvalidArgument("url", "non-standard port is not allowed")
	}

	plat, ok := classifyTargetHost(host)
	if !ok {
		return "", "", errs.InvalidArgument("url", "url host is not an allowlisted Instagram or Threads host")
	}

	cleanPath := strings.TrimSpace(u.Path)
	if cleanPath == "" || cleanPath == "/" {
		return "", "", errs.InvalidArgument("url", "url must point to a specific post or profile path")
	}

	canon := &url.URL{
		Scheme: "https",
		Host:   strings.ToLower(strings.TrimSuffix(host, ".")),
		Path:   cleanPath,
	}
	return plat, canon.String(), nil
}

// Lookup resolves official Meta oEmbed metadata for rawURL.
// Raw HTML is never requested for script execution (omitscript=true) and is
// discarded completely on decode.
func (c *HTTPClient) Lookup(ctx context.Context, rawURL, token string) (Card, error) {
	if c == nil {
		return Card{}, errs.New(errs.CodeUnavailable, "oembed client is not configured")
	}
	platform, canonical, err := ValidateAndCanonicalizeURL(rawURL)
	if err != nil {
		return Card{}, err
	}

	q := url.Values{}
	q.Set("url", canonical)
	q.Set("omitscript", "true")

	var (
		client   *graph.Client
		endpoint string
	)
	switch platform {
	case PlatformInstagram:
		client = c.IGGraph
		endpoint = "instagram_oembed"
		q.Set("fields", igOEmbedFields)
	case PlatformThreads:
		client = c.ThreadsGraph
		endpoint = "oembed"
	default:
		return Card{}, errs.InvalidArgument("url", "unsupported oembed platform")
	}

	if client == nil {
		return Card{}, errs.New(errs.CodeUnavailable, fmt.Sprintf("oembed %s graph client is not configured", platform))
	}

	var wire wireResponse
	if err := client.Get(ctx, endpoint, token, q, &wire); err != nil {
		return Card{}, mapOEmbedError(err, platform)
	}

	return Card{
		Platform:        platform,
		CanonicalURL:    canonical,
		AuthorName:      wire.AuthorName,
		AuthorID:        wire.AuthorID,
		ProviderName:    wire.ProviderName,
		Title:           wire.Title,
		ThumbnailURL:    wire.ThumbnailURL,
		ThumbnailWidth:  wire.ThumbnailWidth,
		ThumbnailHeight: wire.ThumbnailHeight,
		MediaID:         wire.MediaID,
	}, nil
}

func mapOEmbedError(err error, platform string) error {
	e, ok := errs.As(err)
	if !ok || e == nil || e.Upstream == nil {
		return err
	}
	if e.Upstream.Code == 10 || e.Upstream.Code == 200 {
		return errs.New(
			errs.CodeMissingScope,
			fmt.Sprintf("Meta oEmbed Read permission is required for %s oEmbed lookup", platform),
			errs.WithUpstream(*e.Upstream),
			errs.WithDetails{
				"reason":        ReasonOEmbedReadRequired,
				"platform":      platform,
				"upstream_code": e.Upstream.Code,
			},
			errs.WithHint("Approve the Meta oEmbed Read feature in Meta App Review or supply a token with oEmbed Read access."),
		)
	}
	return err
}
