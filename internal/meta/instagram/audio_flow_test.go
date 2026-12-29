package instagram_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
)

func TestFlow_IGSearchAudio_TrendingDefaults(t *testing.T) {
	var (
		capturedPath  string
		capturedQuery string
		hasQueryParam bool
		capturedAuth  string
	)
	client := newTestDiscoveryClient(func(req *http.Request) (*http.Response, error) {
		capturedPath = req.URL.Path
		capturedQuery = req.URL.RawQuery
		hasQueryParam = req.URL.Query().Has("search_query")
		capturedAuth = req.Header.Get("Authorization")
		return jsonResponse(http.StatusOK, []byte(`{
			"data": [
				{
					"id": "9988776655",
					"title": "Summer Horizon",
					"artist_name": "Synth Wave",
					"audio_type": "music",
					"duration_ms": 30000,
					"is_trending": true,
					"explicit": false,
					"preview_url": "https://cdn.example.invalid/preview.mp3"
				}
			],
			"paging": {
				"cursors": {"after": "AUDIO_CUR_1"},
				"next": "https://graph.facebook.com/v22.0/ig_audio?after=AUDIO_CUR_1"
			}
		}`)), nil
	})

	res, err := client.SearchAudio(context.Background(), "explicit-tok", "", "", 0)
	if err != nil {
		t.Fatalf("SearchAudio(trending): %v", err)
	}
	if capturedPath != "/v22.0/ig_audio" {
		t.Errorf("path = %q, want /v22.0/ig_audio", capturedPath)
	}
	if capturedAuth != "Bearer explicit-tok" {
		t.Errorf("Authorization = %q, want Bearer explicit-tok", capturedAuth)
	}
	if hasQueryParam {
		t.Errorf("search_query must be omitted when empty, got query %q", capturedQuery)
	}
	if capturedQuery != "audio_type=music&limit=10" {
		t.Errorf("query = %q, want audio_type=music&limit=10", capturedQuery)
	}
	if len(res.Tracks) != 1 {
		t.Fatalf("len(Tracks) = %d, want 1", len(res.Tracks))
	}
	tr := res.Tracks[0]
	if tr.ID != "9988776655" || tr.Title != "Summer Horizon" || tr.ArtistName != "Synth Wave" || !tr.IsTrending || tr.DurationMs != 30000 {
		t.Errorf("unexpected track: %+v", tr)
	}
	if res.NextCursor != "AUDIO_CUR_1" {
		t.Errorf("NextCursor = %q, want AUDIO_CUR_1", res.NextCursor)
	}
}

func TestFlow_IGSearchAudio_SearchQueryAndOriginalSound(t *testing.T) {
	var capturedAudioType, capturedSearchQuery, capturedLimit string
	client := newTestDiscoveryClient(func(req *http.Request) (*http.Response, error) {
		q := req.URL.Query()
		capturedAudioType = q.Get("audio_type")
		capturedSearchQuery = q.Get("search_query")
		capturedLimit = q.Get("limit")
		return jsonResponse(http.StatusOK, []byte(`{
			"data": [
				{
					"id": "1122334455",
					"title": "Cafe Ambient Loop",
					"artist_name": "creator_one",
					"audio_type": "original_sound",
					"duration_ms": 15000,
					"is_trending": false,
					"explicit": true
				}
			]
		}`)), nil
	})

	res, err := client.SearchAudio(context.Background(), "", "original_sound", "cafe ambient", 25)
	if err != nil {
		t.Fatalf("SearchAudio(search): %v", err)
	}
	if capturedAudioType != "original_sound" || capturedSearchQuery != "cafe ambient" || capturedLimit != "25" {
		t.Errorf("params = (audio_type=%q, search_query=%q, limit=%q)", capturedAudioType, capturedSearchQuery, capturedLimit)
	}
	if len(res.Tracks) != 1 || res.Tracks[0].ID != "1122334455" || !res.Tracks[0].Explicit {
		t.Errorf("unexpected tracks: %+v", res.Tracks)
	}
	if res.NextCursor != "" {
		t.Errorf("NextCursor = %q, want empty", res.NextCursor)
	}
}

func TestFlow_IGSearchAudio_ValidationAndErrors(t *testing.T) {
	var called bool
	client := newTestDiscoveryClient(func(req *http.Request) (*http.Response, error) {
		called = true
		return jsonResponse(http.StatusOK, []byte(`{"data":[]}`)), nil
	})

	ctx := context.Background()
	if _, err := client.SearchAudio(ctx, "", "podcast", "", 10); err == nil {
		t.Fatalf("expected error for invalid audio_type")
	} else if de, ok := errs.As(err); !ok || de.Code != errs.CodeInvalidArgument {
		t.Errorf("err = %v, want invalid_argument", err)
	}
	if _, err := client.SearchAudio(ctx, "", "music", "", -1); err == nil {
		t.Fatalf("expected error for limit=-1")
	} else if de, ok := errs.As(err); !ok || de.Code != errs.CodeInvalidArgument {
		t.Errorf("err = %v, want invalid_argument", err)
	}
	if _, err := client.SearchAudio(ctx, "", "music", "", 26); err == nil {
		t.Fatalf("expected error for limit=26")
	} else if de, ok := errs.As(err); !ok || de.Code != errs.CodeInvalidArgument {
		t.Errorf("err = %v, want invalid_argument", err)
	}
	if called {
		t.Errorf("HTTP client should not be called on validation errors")
	}

	// Upstream error classification: code 190 -> reauth_required; code 10 -> account_ineligible.
	t.Run("oauth_190_reauth_required", func(t *testing.T) {
		c := newTestDiscoveryClient(func(req *http.Request) (*http.Response, error) {
			return jsonResponse(http.StatusUnauthorized, []byte(`{
				"error": {
					"message": "Invalid OAuth access token.",
					"type": "OAuthException",
					"code": 190
				}
			}`)), nil
		})
		_, err := c.SearchAudio(ctx, "", "music", "lofi", 5)
		de, ok := errs.As(err)
		if !ok || de.Code != errs.CodeReauthRequired {
			t.Errorf("err = %v, want reauth_required", err)
		}
	})

	t.Run("code_10_account_ineligible", func(t *testing.T) {
		c := newTestDiscoveryClient(func(req *http.Request) (*http.Response, error) {
			return jsonResponse(http.StatusForbidden, []byte(`{
				"error": {
					"message": "Application does not have permission for this action",
					"type": "OAuthException",
					"code": 10
				}
			}`)), nil
		})
		_, err := c.SearchAudio(ctx, "", "music", "", 5)
		de, ok := errs.As(err)
		if !ok || de.Code != errs.CodeAccountIneligible {
			t.Errorf("err = %v, want account_ineligible", err)
		}
	})

	t.Run("create_container_with_audio_serializes_json", func(t *testing.T) {
		var gotAudioConfig string
		c := newTestDiscoveryClient(func(req *http.Request) (*http.Response, error) {
			if err := req.ParseForm(); err != nil {
				t.Fatalf("ParseForm: %v", err)
			}
			gotAudioConfig = req.Form.Get("audio_configuration")
			return jsonResponse(http.StatusOK, []byte(`{"id":"17900000000099901"}`)), nil
		})
		av, vv := 80, 20
		id, err := c.CreateContainerWithAudio(ctx, instagram.ContainerSpec{
			MediaType: "REELS",
			VideoURL:  "https://cdn.example.invalid/reel.mp4",
		}, &instagram.AudioConfig{
			AudioID:     "9988776655",
			AudioVolume: &av,
			VideoVolume: &vv,
		})
		if err != nil {
			t.Fatalf("CreateContainerWithAudio: %v", err)
		}
		if id != "17900000000099901" {
			t.Errorf("id = %q, want 17900000000099901", id)
		}
		want := `{"audio_id":"9988776655","audio_volume":80,"video_volume":20}`
		if gotAudioConfig != want {
			t.Errorf("audio_configuration = %q, want %q", gotAudioConfig, want)
		}
	})
}
