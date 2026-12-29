package oembed

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (f roundTripFunc) Do(req *http.Request) (*http.Response, error) {
	return f(req)
}

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestValidateAndCanonicalizeURL(t *testing.T) {
	tests := []struct {
		name      string
		raw       string
		wantPlat  string
		wantCanon string
		wantErr   bool
	}{
		{
			name:      "instagram reel strips igsh and utm",
			raw:       "https://www.instagram.com/reel/ABC123/?igsh=xyz&utm_source=ig_web#frag",
			wantPlat:  PlatformInstagram,
			wantCanon: "https://www.instagram.com/reel/ABC123/",
		},
		{
			name:      "bare instagram post",
			raw:       "https://instagram.com/p/XYZ789/?utm_medium=share",
			wantPlat:  PlatformInstagram,
			wantCanon: "https://instagram.com/p/XYZ789/",
		},
		{
			name:      "threads net post",
			raw:       "https://www.threads.net/@creator/post/C12345?xmt=AQG",
			wantPlat:  PlatformThreads,
			wantCanon: "https://www.threads.net/@creator/post/C12345",
		},
		{
			name:      "threads com post",
			raw:       "https://threads.com/@creator/post/C67890?igsh=123",
			wantPlat:  PlatformThreads,
			wantCanon: "https://threads.com/@creator/post/C67890",
		},
		{
			name:    "reject http scheme",
			raw:     "http://www.instagram.com/reel/ABC123/",
			wantErr: true,
		},
		{
			name:    "reject userinfo",
			raw:     "https://user:pass@www.instagram.com/reel/ABC123/",
			wantErr: true,
		},
		{
			name:    "reject ip literal",
			raw:     "https://169.254.169.254/latest/meta-data",
			wantErr: true,
		},
		{
			name:    "reject unknown host",
			raw:     "https://evil.example.com/reel/ABC123/",
			wantErr: true,
		},
		{
			name:    "reject suffix spoof host",
			raw:     "https://evil-instagram.com/reel/ABC123/",
			wantErr: true,
		},
		{
			name:    "reject non-443 port",
			raw:     "https://www.instagram.com:8443/reel/ABC123/",
			wantErr: true,
		},
		{
			name:    "reject root path",
			raw:     "https://www.instagram.com/",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			plat, canon, err := ValidateAndCanonicalizeURL(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got plat=%q canon=%q", tc.raw, plat, canon)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.raw, err)
			}
			if plat != tc.wantPlat {
				t.Errorf("platform = %q, want %q", plat, tc.wantPlat)
			}
			if canon != tc.wantCanon {
				t.Errorf("canonical = %q, want %q", canon, tc.wantCanon)
			}
		})
	}
}

func TestLookup_Instagram_StripsHTMLAndQueryParams(t *testing.T) {
	var seenURL string
	var seenOmitScript string
	var seenEndpoint string
	var seenAuth string

	client := NewFromDoer(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		seenEndpoint = req.URL.Host + req.URL.Path
		seenURL = req.URL.Query().Get("url")
		seenOmitScript = req.URL.Query().Get("omitscript")
		seenAuth = req.Header.Get("Authorization")
		return jsonResponse(http.StatusOK, `{
			"author_name": "creator_one",
			"author_id": "17841400001",
			"provider_name": "Instagram",
			"title": "Top 5 editing tips",
			"thumbnail_url": "https://cdn.example.test/thumb.jpg",
			"thumbnail_width": 640,
			"thumbnail_height": 1138,
			"media_id": "17900000001",
			"html": "<blockquote><script async src=\"https://evil.example/embed.js\"></script></blockquote>"
		}`), nil
	}))

	card, err := client.Lookup(context.Background(), "https://www.instagram.com/reel/ABC123/?igsh=secret&utm_source=ig", "tok_test")
	if err != nil {
		t.Fatalf("Lookup failed: %v", err)
	}
	if seenEndpoint != "graph.facebook.com/v22.0/instagram_oembed" {
		t.Errorf("endpoint = %q, want graph.facebook.com/v22.0/instagram_oembed", seenEndpoint)
	}
	if seenURL != "https://www.instagram.com/reel/ABC123/" {
		t.Errorf("forwarded url = %q, want stripped canonical url", seenURL)
	}
	if seenOmitScript != "true" {
		t.Errorf("omitscript = %q, want true", seenOmitScript)
	}
	if seenAuth != "Bearer tok_test" {
		t.Errorf("Authorization = %q, want Bearer tok_test", seenAuth)
	}
	if card.Platform != PlatformInstagram || card.AuthorName != "creator_one" || card.MediaID != "17900000001" {
		t.Fatalf("unexpected card: %+v", card)
	}

	raw, err := json.Marshal(card)
	if err != nil {
		t.Fatalf("marshal card: %v", err)
	}
	if strings.Contains(string(raw), "<script") || strings.Contains(string(raw), `"html"`) {
		t.Fatalf("card JSON leaked raw html/script: %s", string(raw))
	}
}

func TestLookup_Threads_AndCode10Mapping(t *testing.T) {
	t.Run("threads oembed success", func(t *testing.T) {
		var seenEndpoint string
		client := NewFromDoer(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			seenEndpoint = req.URL.Host + req.URL.Path
			return jsonResponse(http.StatusOK, `{
				"author_name": "threads_creator",
				"provider_name": "Threads",
				"title": "Shipping v1.4",
				"html": "<blockquote><script>alert(1)</script></blockquote>"
			}`), nil
		}))

		card, err := client.Lookup(context.Background(), "https://www.threads.net/@threads_creator/post/C999?utm_source=web", "tok_th")
		if err != nil {
			t.Fatalf("Lookup failed: %v", err)
		}
		if seenEndpoint != "graph.threads.net/v1.0/oembed" {
			t.Errorf("endpoint = %q, want graph.threads.net/v1.0/oembed", seenEndpoint)
		}
		if card.Platform != PlatformThreads || card.AuthorName != "threads_creator" {
			t.Fatalf("unexpected card: %+v", card)
		}
	})

	for _, code := range []int{10, 200} {
		t.Run("meta permission error maps to meta_oembed_read_required", func(t *testing.T) {
			client := NewFromDoer(roundTripFunc(func(req *http.Request) (*http.Response, error) {
				body, _ := json.Marshal(map[string]any{
					"error": map[string]any{
						"message": "Application does not have permission for this action",
						"type":    "OAuthException",
						"code":    code,
					},
				})
				return jsonResponse(http.StatusForbidden, string(body)), nil
			}))

			_, err := client.Lookup(context.Background(), "https://www.instagram.com/reel/ABC123/", "tok_ig")
			e, ok := errs.As(err)
			if !ok {
				t.Fatalf("expected *errs.Error, got %T: %v", err, err)
			}
			if e.Code != errs.CodeMissingScope {
				t.Errorf("code = %s, want %s", e.Code, errs.CodeMissingScope)
			}
			if got := e.Details["reason"]; got != ReasonOEmbedReadRequired {
				t.Errorf("reason = %v, want %s", got, ReasonOEmbedReadRequired)
			}
		})
	}
}
