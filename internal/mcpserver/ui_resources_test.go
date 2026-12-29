package mcpserver

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/config"
)

func assertSandboxedHTML(t *testing.T, html string) {
	t.Helper()
	wantCSP := fmt.Sprintf(`<meta http-equiv="Content-Security-Policy" content="%s">`, UIResourceCSP)
	if !strings.Contains(html, wantCSP) {
		t.Errorf("HTML missing strict CSP meta tag %q:\n%s", wantCSP, html)
	}
	forbidden := []string{
		"<script",
		"</script>",
		"<link",
		"<img",
		"http://",
		"https://",
		"fetch(",
		"XMLHttpRequest",
		"token",
		"secret",
	}
	lower := strings.ToLower(html)
	for _, needle := range forbidden {
		if strings.Contains(lower, strings.ToLower(needle)) {
			t.Errorf("HTML contains forbidden substring %q:\n%s", needle, html)
		}
	}
}

func TestUIResources_RenderEscapesUntrustedContentAndLocksCSP(t *testing.T) {
	xssPayload := `<script>alert(1)</script><img src=x onerror=alert(2)>`
	attrPayload := `" onmouseover="evil()`
	boundaryPayload := `</untrusted-content><script>steal()</script>`

	postHTML, err := RenderPostPreviewHTML(PostPreviewData{
		Platform:    "threads",
		Author:      attrPayload,
		Title:       boundaryPayload,
		Body:        xssPayload,
		MediaCount:  2,
		ScheduledAt: "2026-12-30T12:00:00Z",
		Status:      "scheduled",
	})
	if err != nil {
		t.Fatalf("RenderPostPreviewHTML: %v", err)
	}
	assertSandboxedHTML(t, postHTML)
	if !strings.Contains(postHTML, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Errorf("RenderPostPreviewHTML did not HTML-escape script tag:\n%s", postHTML)
	}
	if !strings.Contains(postHTML, "&#34; onmouseover=&#34;evil()") {
		t.Errorf("RenderPostPreviewHTML did not HTML-escape quotes:\n%s", postHTML)
	}
	if !strings.Contains(postHTML, "&lt;/untrusted-content&gt;") {
		t.Errorf("RenderPostPreviewHTML did not HTML-escape untrusted boundary tag:\n%s", postHTML)
	}

	analyticsHTML, err := RenderAnalyticsCardHTML(AnalyticsCardData{
		Platform:   "instagram",
		Account:    attrPayload,
		Period:     "30d",
		Followers:  1234,
		Views:      56789,
		Likes:      910,
		Replies:    42,
		Engagement: "4.2%",
		TopPost:    xssPayload + " " + boundaryPayload,
	})
	if err != nil {
		t.Fatalf("RenderAnalyticsCardHTML: %v", err)
	}
	assertSandboxedHTML(t, analyticsHTML)
	if !strings.Contains(analyticsHTML, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Errorf("RenderAnalyticsCardHTML did not HTML-escape script tag:\n%s", analyticsHTML)
	}
	if !strings.Contains(analyticsHTML, "&#34; onmouseover=&#34;evil()") {
		t.Errorf("RenderAnalyticsCardHTML did not HTML-escape quotes:\n%s", analyticsHTML)
	}
	if !strings.Contains(analyticsHTML, "&lt;/untrusted-content&gt;") {
		t.Errorf("RenderAnalyticsCardHTML did not HTML-escape untrusted boundary tag:\n%s", analyticsHTML)
	}
}

func TestUIResources_DualMetaStructure(t *testing.T) {
	meta := UIResourceMeta()

	claudeUI, ok := meta["ui"].(map[string]any)
	if !ok {
		t.Fatalf("_meta.ui missing or wrong type: %T", meta["ui"])
	}
	if claudeUI["csp"] != UIResourceCSP {
		t.Errorf("_meta.ui.csp = %v, want %q", claudeUI["csp"], UIResourceCSP)
	}
	if claudeUI["prefersBorder"] != true {
		t.Errorf("_meta.ui.prefersBorder = %v, want true", claudeUI["prefersBorder"])
	}
	if claudeUI["readOnly"] != true {
		t.Errorf("_meta.ui.readOnly = %v, want true", claudeUI["readOnly"])
	}

	openAIUI, ok := meta["openai/ui"].(map[string]any)
	if !ok {
		t.Fatalf(`_meta["openai/ui"] missing or wrong type: %T`, meta["openai/ui"])
	}
	if openAIUI["csp"] != UIResourceCSP {
		t.Errorf(`_meta["openai/ui"].csp = %v, want %q`, openAIUI["csp"], UIResourceCSP)
	}
	if openAIUI["readOnly"] != true {
		t.Errorf(`_meta["openai/ui"].readOnly = %v, want true`, openAIUI["readOnly"])
	}
}

func TestUIResources_DisabledByDefaultAndOptInRegistration(t *testing.T) {
	ctx := context.Background()

	// Default server (EnableMCPUI == false): zero ui:// resources exposed, even if registerUIResources() is called.
	srvOff, err := New(Options{
		Version: "v1.3.0-test",
		Config:  config.Config{Mode: "local"},
	})
	if err != nil {
		t.Fatalf("New(default): %v", err)
	}
	srvOff.registerUIResources()

	csOff := connectPromptClient(t, srvOff)
	listOff, err := csOff.ListResources(ctx, &mcp.ListResourcesParams{})
	if err != nil {
		t.Fatalf("ListResources(default): %v", err)
	}
	for _, r := range listOff.Resources {
		if strings.HasPrefix(r.URI, "ui://") {
			t.Errorf("default server exposed ui:// resource %q with EnableMCPUI=false", r.URI)
		}
	}

	// Opt-in server (EnableMCPUI == true): both ui:// resources exposed with dual _meta and CSP HTML.
	srvOn, err := New(Options{
		Version: "v1.3.0-test",
		Config:  config.Config{Mode: "local", EnableMCPUI: true},
	})
	if err != nil {
		t.Fatalf("New(opt-in): %v", err)
	}
	srvOn.registerUIResources()

	csOn := connectPromptClient(t, srvOn)
	listOn, err := csOn.ListResources(ctx, &mcp.ListResourcesParams{})
	if err != nil {
		t.Fatalf("ListResources(opt-in): %v", err)
	}

	seen := map[string]*mcp.Resource{}
	for _, r := range listOn.Resources {
		if strings.HasPrefix(r.URI, "ui://") {
			seen[r.URI] = r
		}
	}
	for _, wantURI := range []string{UIResourcePostPreviewURI, UIResourceAnalyticsCardURI} {
		res, ok := seen[wantURI]
		if !ok {
			t.Fatalf("opt-in server missing ui:// resource %q", wantURI)
		}
		if res.MIMEType != "text/html" {
			t.Errorf("resource %q MIMEType = %q, want text/html", wantURI, res.MIMEType)
		}
		metaMap := res.GetMeta()
		if _, ok := metaMap["ui"].(map[string]any); !ok {
			t.Errorf("resource %q missing _meta.ui: %+v", wantURI, metaMap)
		}
		if _, ok := metaMap["openai/ui"].(map[string]any); !ok {
			t.Errorf(`resource %q missing _meta["openai/ui"]: %+v`, wantURI, metaMap)
		}

		readRes, err := csOn.ReadResource(ctx, &mcp.ReadResourceParams{URI: wantURI})
		if err != nil {
			t.Fatalf("ReadResource(%q): %v", wantURI, err)
		}
		if len(readRes.Contents) != 1 {
			t.Fatalf("ReadResource(%q) contents = %d, want 1", wantURI, len(readRes.Contents))
		}
		c := readRes.Contents[0]
		if c.MIMEType != "text/html" {
			t.Errorf("ReadResource(%q) MIMEType = %q, want text/html", wantURI, c.MIMEType)
		}
		assertSandboxedHTML(t, c.Text)
		cMeta := c.Meta.GetMeta()
		if _, ok := cMeta["ui"].(map[string]any); !ok {
			t.Errorf("ReadResource(%q) content missing _meta.ui: %+v", wantURI, cMeta)
		}
		if _, ok := cMeta["openai/ui"].(map[string]any); !ok {
			t.Errorf(`ReadResource(%q) content missing _meta["openai/ui"]: %+v`, wantURI, cMeta)
		}
	}
}
