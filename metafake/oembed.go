package metafake

import "strings"

const (
	// EndpointIGOEmbed is the metafake endpoint key for GET /{v}/instagram_oembed.
	EndpointIGOEmbed = "ig_oembed"
	// EndpointThreadsOEmbed is the metafake endpoint key for GET /v1.0/oembed.
	EndpointThreadsOEmbed = "threads_oembed"
)

func init() {
	igHandlers[EndpointIGOEmbed] = handleIGOEmbed
	handlers[EndpointThreadsOEmbed] = handleThreadsOEmbed
}

// handleIGOEmbed serves GET /{v}/instagram_oembed with deterministic fixtures,
// including a prompt-injection + <script> HTML fixture to prove raw HTML is discarded.
func handleIGOEmbed(x *exchange) response {
	rawURL := strings.TrimSpace(x.params.Get("url"))
	if rawURL == "" {
		return x.fail("error_invalid_param")
	}
	lower := strings.ToLower(rawURL)
	if strings.Contains(lower, "missing_scope") {
		return x.fail("oembed/error_oembed_read_required")
	}
	if strings.Contains(lower, "injection") || strings.Contains(lower, "xss") {
		return x.ok(x.tmpl("oembed/instagram_injection"))
	}
	return x.ok(x.tmpl("oembed/instagram_ok"))
}

// handleThreadsOEmbed serves GET /v1.0/oembed with deterministic fixtures
// containing raw <script> HTML to prove oEmbed clients discard raw HTML.
func handleThreadsOEmbed(x *exchange) response {
	rawURL := strings.TrimSpace(x.params.Get("url"))
	if rawURL == "" {
		return x.fail("error_invalid_param")
	}
	lower := strings.ToLower(rawURL)
	if strings.Contains(lower, "missing_scope") {
		return x.fail("oembed/error_oembed_read_required")
	}
	return x.ok(x.tmpl("oembed/threads_ok"))
}
