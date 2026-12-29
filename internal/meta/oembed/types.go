// Package oembed implements the R3-clean official Meta oEmbed client for
// Instagram and Threads public post URLs (EPIC-33, STORY-33-03).
package oembed

const (
	// PlatformInstagram identifies an Instagram oEmbed target URL.
	PlatformInstagram = "instagram"
	// PlatformThreads identifies a Threads oEmbed target URL.
	PlatformThreads = "threads"

	// ReasonOEmbedReadRequired is returned in errs.WithDetails["reason"] when Meta
	// rejects an oEmbed request with code 10 or 200 (missing Meta oEmbed Read feature).
	ReasonOEmbedReadRequired = "meta_oembed_read_required"
)

// Card holds official Meta oEmbed metadata with raw HTML stripped.
// Callers MUST treat AuthorName, ProviderName, and Title as untrusted third-party text
// (source: "meta_oembed").
type Card struct {
	Platform        string `json:"platform"`
	CanonicalURL    string `json:"canonical_url"`
	AuthorName      string `json:"author_name,omitempty"`
	AuthorID        string `json:"author_id,omitempty"`
	ProviderName    string `json:"provider_name,omitempty"`
	Title           string `json:"title,omitempty"`
	ThumbnailURL    string `json:"thumbnail_url,omitempty"`
	ThumbnailWidth  int    `json:"thumbnail_width,omitempty"`
	ThumbnailHeight int    `json:"thumbnail_height,omitempty"`
	MediaID         string `json:"media_id,omitempty"`
}

// wireResponse decodes the Meta oEmbed JSON payload while intentionally omitting
// the raw "html" field so embedded <script> tags are never retained or returned.
type wireResponse struct {
	AuthorName      string `json:"author_name"`
	AuthorID        string `json:"author_id"`
	ProviderName    string `json:"provider_name"`
	Title           string `json:"title"`
	ThumbnailURL    string `json:"thumbnail_url"`
	ThumbnailWidth  int    `json:"thumbnail_width"`
	ThumbnailHeight int    `json:"thumbnail_height"`
	MediaID         string `json:"media_id"`
}
