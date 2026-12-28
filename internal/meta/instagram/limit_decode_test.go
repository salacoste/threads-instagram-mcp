package instagram_test

import (
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
)

// T-16-05-1
// FR-113 AC1
func TestDecodePublishingLimit_ConfigAndUsage(t *testing.T) {
	t.Run("valid-initial-fixture", func(t *testing.T) {
		got, err := instagram.DecodePublishingLimit(loadFixtureBody(t, "content_publishing_limit.json"))
		if err != nil {
			t.Fatalf("DecodePublishingLimit(content_publishing_limit): %v", err)
		}
		if got.Total != 50 || got.Window != 24*time.Hour || got.Used != 0 {
			t.Errorf("got %+v, want Total=50 Window=24h Used=0", got)
		}
	})

	t.Run("valid-after-carousel-and-story-fixture", func(t *testing.T) {
		got, err := instagram.DecodePublishingLimit(loadFixtureBody(t, "publishing_limit_after_carousel_and_story.json"))
		if err != nil {
			t.Fatalf("DecodePublishingLimit(after_carousel_and_story): %v", err)
		}
		if got.Total != 50 || got.Window != 24*time.Hour || got.Used != 2 {
			t.Errorf("got %+v, want Total=50 Window=24h Used=2", got)
		}
	})

	t.Run("valid-limit-100", func(t *testing.T) {
		body := []byte(`{"data":[{"config":{"quota_total":100,"quota_duration":86400},"quota_usage":3}]}`)
		got, err := instagram.DecodePublishingLimit(body)
		if err != nil {
			t.Fatalf("DecodePublishingLimit(limit-100): %v", err)
		}
		if got.Total != 100 || got.Window != 24*time.Hour || got.Used != 3 {
			t.Errorf("got %+v, want Total=100 Window=24h Used=3", got)
		}
	})

	invalidCases := []struct {
		name string
		body []byte
	}{
		{"missing-config", []byte(`{"data":[{"quota_usage":3}]}`)},
		{"empty-data", []byte(`{"data":[]}`)},
		{"quota-total-zero", []byte(`{"data":[{"config":{"quota_total":0,"quota_duration":86400},"quota_usage":0}]}`)},
		{"quota-total-negative", []byte(`{"data":[{"config":{"quota_total":-5,"quota_duration":86400},"quota_usage":0}]}`)},
		{"quota-duration-zero", []byte(`{"data":[{"config":{"quota_total":50,"quota_duration":0},"quota_usage":0}]}`)},
		{"negative-usage", []byte(`{"data":[{"config":{"quota_total":50,"quota_duration":86400},"quota_usage":-1}]}`)},
		{"malformed-json", []byte(`{not-json`)},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := instagram.DecodePublishingLimit(tc.body); err == nil {
				t.Errorf("DecodePublishingLimit(%s) = nil error, want error", tc.name)
			}
		})
	}
}
