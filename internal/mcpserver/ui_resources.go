package mcpserver

import (
	"bytes"
	"context"
	"html/template"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// UIResourcePostPreviewURI is the opt-in MCP UI preview resource for posts/drafts (STORY-30-05).
	UIResourcePostPreviewURI = "ui://threads-instagram-mcp/post-preview"
	// UIResourceAnalyticsCardURI is the opt-in MCP UI summary card resource for analytics (STORY-30-05).
	UIResourceAnalyticsCardURI = "ui://threads-instagram-mcp/analytics-card"
	// UIResourceCSP is the strict Content-Security-Policy enforced on all ui:// preview documents (NFR-30-3).
	UIResourceCSP = "default-src 'none'; style-src 'unsafe-inline'"
)

// PostPreviewData supplies display fields rendered into the sandboxed post-preview UI card.
// All string fields may originate from untrusted Meta content or local drafts and are HTML-escaped.
type PostPreviewData struct {
	Platform    string
	Author      string
	Title       string
	Body        string
	MediaCount  int
	ScheduledAt string
	Status      string
}

// AnalyticsCardData supplies summary metrics and labels rendered into the sandboxed analytics UI card.
// All string fields may originate from untrusted Meta content and are HTML-escaped.
type AnalyticsCardData struct {
	Platform   string
	Account    string
	Period     string
	Followers  int64
	Views      int64
	Likes      int64
	Replies    int64
	Engagement string
	TopPost    string
}

var (
	postPreviewTmpl = template.Must(template.New("post-preview").Parse(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'">
  <title>Post Preview</title>
  <style>
    :root { color-scheme: light dark; font-family: system-ui, -apple-system, sans-serif; }
    body { margin: 0; padding: 16px; background: transparent; }
    .card { border: 1px solid #d0d7de; border-radius: 12px; padding: 16px; max-width: 520px; }
    .meta { display: flex; justify-content: space-between; font-size: 12px; opacity: 0.75; margin-bottom: 8px; }
    .title { font-size: 16px; font-weight: 600; margin: 0 0 8px 0; }
    .body { font-size: 14px; line-height: 1.5; white-space: pre-wrap; margin: 0 0 12px 0; }
    .footer { font-size: 12px; opacity: 0.8; display: flex; gap: 12px; flex-wrap: wrap; }
  </style>
</head>
<body>
  <article class="card" data-readonly="true">
    <div class="meta">
      <span>{{.Platform}} &middot; {{.Author}}</span>
      <span>{{.Status}}</span>
    </div>
    {{if .Title}}<h1 class="title">{{.Title}}</h1>{{end}}
    <p class="body">{{.Body}}</p>
    <div class="footer">
      <span>Media items: {{.MediaCount}}</span>
      {{if .ScheduledAt}}<span>Scheduled: {{.ScheduledAt}}</span>{{end}}
    </div>
  </article>
</body>
</html>
`))

	analyticsCardTmpl = template.Must(template.New("analytics-card").Parse(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'">
  <title>Analytics Summary</title>
  <style>
    :root { color-scheme: light dark; font-family: system-ui, -apple-system, sans-serif; }
    body { margin: 0; padding: 16px; background: transparent; }
    .card { border: 1px solid #d0d7de; border-radius: 12px; padding: 16px; max-width: 520px; }
    .header { display: flex; justify-content: space-between; font-size: 12px; opacity: 0.75; margin-bottom: 12px; }
    .grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 10px; margin: 0 0 12px 0; }
    .metric { border: 1px solid #d0d7de; border-radius: 8px; padding: 8px 10px; }
    .label { font-size: 11px; opacity: 0.75; text-transform: uppercase; }
    .value { font-size: 18px; font-weight: 600; margin-top: 2px; }
    .top-post { font-size: 13px; line-height: 1.4; opacity: 0.9; margin: 0; }
  </style>
</head>
<body>
  <section class="card" data-readonly="true">
    <div class="header">
      <span>{{.Platform}} &middot; {{.Account}}</span>
      <span>{{.Period}}</span>
    </div>
    <dl class="grid">
      <div class="metric"><dt class="label">Followers</dt><dd class="value">{{.Followers}}</dd></div>
      <div class="metric"><dt class="label">Views</dt><dd class="value">{{.Views}}</dd></div>
      <div class="metric"><dt class="label">Likes</dt><dd class="value">{{.Likes}}</dd></div>
      <div class="metric"><dt class="label">Replies</dt><dd class="value">{{.Replies}}</dd></div>
    </dl>
    {{if .Engagement}}<p class="top-post">Engagement: {{.Engagement}}</p>{{end}}
    {{if .TopPost}}<p class="top-post">Top post: {{.TopPost}}</p>{{end}}
  </section>
</body>
</html>
`))
)

// UIResourceMeta returns dual host metadata annotations for Claude MCP Apps (_meta.ui)
// and ChatGPT Apps SDK (_meta["openai/ui"]).
func UIResourceMeta() map[string]any {
	return map[string]any{
		"ui": map[string]any{
			"csp":           UIResourceCSP,
			"prefersBorder": true,
			"readOnly":      true,
		},
		"openai/ui": map[string]any{
			"csp":      UIResourceCSP,
			"readOnly": true,
		},
	}
}

// RenderPostPreviewHTML renders a CSP-locked, HTML-escaped post preview card using html/template.
func RenderPostPreviewHTML(data PostPreviewData) (string, error) {
	var buf bytes.Buffer
	if err := postPreviewTmpl.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// RenderAnalyticsCardHTML renders a CSP-locked, HTML-escaped analytics summary card using html/template.
func RenderAnalyticsCardHTML(data AnalyticsCardData) (string, error) {
	var buf bytes.Buffer
	if err := analyticsCardTmpl.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// registerUIResources registers experimental sandboxed ui:// preview resources ONLY when
// Config.EnableMCPUI is explicitly enabled (NFR-30-3).
func (s *Server) registerUIResources() {
	if s == nil || s.sdk == nil || !s.opts.Config.EnableMCPUI {
		return
	}

	meta := mcp.Meta(UIResourceMeta())

	s.sdk.AddResource(&mcp.Resource{
		URI:         UIResourcePostPreviewURI,
		Name:        "ui_post_preview",
		Title:       "Post & Draft Preview",
		Description: "Experimental read-only sandboxed HTML preview card for Threads and Instagram posts/drafts (requires --enable-mcp-ui).",
		MIMEType:    "text/html",
		Meta:        meta,
	}, s.handlePostPreviewUIResource)

	s.sdk.AddResource(&mcp.Resource{
		URI:         UIResourceAnalyticsCardURI,
		Name:        "ui_analytics_card",
		Title:       "Analytics Summary Card",
		Description: "Experimental read-only sandboxed HTML summary card for account analytics (requires --enable-mcp-ui).",
		MIMEType:    "text/html",
		Meta:        meta,
	}, s.handleAnalyticsCardUIResource)
}

func (s *Server) handlePostPreviewUIResource(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	uri := UIResourcePostPreviewURI
	if req != nil && req.Params != nil && req.Params.URI != "" {
		uri = req.Params.URI
	}
	html, err := RenderPostPreviewHTML(PostPreviewData{
		Platform: "Threads / Instagram",
		Author:   "@preview",
		Title:    "Draft Preview",
		Body:     "No draft selected. Pass draft or post fields into the host preview renderer.",
		Status:   "read-only",
	})
	if err != nil {
		return nil, err
	}
	return &mcp.ReadResourceResult{
		Contents: []*mcp.ResourceContents{
			{
				URI:      uri,
				MIMEType: "text/html",
				Text:     html,
				Meta:     mcp.Meta(UIResourceMeta()),
			},
		},
	}, nil
}

func (s *Server) handleAnalyticsCardUIResource(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	uri := UIResourceAnalyticsCardURI
	if req != nil && req.Params != nil && req.Params.URI != "" {
		uri = req.Params.URI
	}
	html, err := RenderAnalyticsCardHTML(AnalyticsCardData{
		Platform:   "Threads / Instagram",
		Account:    "@preview",
		Period:     "7d",
		Engagement: "read-only preview",
	})
	if err != nil {
		return nil, err
	}
	return &mcp.ReadResourceResult{
		Contents: []*mcp.ResourceContents{
			{
				URI:      uri,
				MIMEType: "text/html",
				Text:     html,
				Meta:     mcp.Meta(UIResourceMeta()),
			},
		},
	}, nil
}
