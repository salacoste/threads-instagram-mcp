package analytics_test

import (
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/analytics"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func TestBuildMediaKit_CombinedThreadsAndInstagram(t *testing.T) {
	kit := analytics.BuildMediaKit(analytics.MediaKitInput{
		CreatorName: "Example Creator",
		GeneratedAt: testkit.T0,
		Accounts: []analytics.MediaKitAccountInput{
			{
				Account: analytics.AccountTarget{
					AccountID: "acc_ig",
					Handle:    "example_ig",
					Platform:  analytics.PlatformInstagram,
				},
				FollowersCount: 25000,
				MediaCount:     180,
				Demographics: &analytics.Demographics{
					Age: []analytics.DemographicBucket{
						{Key: "18-24", Value: 5000},
						{Key: "25-34", Value: 12000},
						{Key: "35-44", Value: 6000},
						{Key: "45-54", Value: 1500},
						{Key: "55+", Value: 500},
					},
					Gender: []analytics.DemographicBucket{
						{Key: "F", Value: 14000},
						{Key: "M", Value: 10500},
						{Key: "U", Value: 500},
					},
					Country: []analytics.DemographicBucket{
						{Key: "US", Value: 15000},
						{Key: "GB", Value: 4000},
						{Key: "CA", Value: 3000},
						{Key: "DE", Value: 2000},
					},
				},
				Posts30d: []analytics.MediaMetric{
					{
						ID:                "ig_reel_1",
						Platform:          analytics.PlatformInstagram,
						MediaType:         "VIDEO",
						MediaProductType:  "REELS",
						Caption:           "Top reel | with pipe & </untrusted-content><script>x</script>",
						Permalink:         "https://instagram.com/reel/abc",
						Reach:             5000,
						TotalInteractions: 750, // 15%
					},
				},
				Posts90d: []analytics.MediaMetric{
					{
						ID:                "ig_reel_1",
						Platform:          analytics.PlatformInstagram,
						MediaType:         "VIDEO",
						MediaProductType:  "REELS",
						Caption:           "Top reel | with pipe & </untrusted-content><script>x</script>",
						Permalink:         "https://instagram.com/reel/abc",
						Reach:             5000,
						TotalInteractions: 750,
					},
					{
						ID:                "ig_img_2",
						Platform:          analytics.PlatformInstagram,
						MediaType:         "IMAGE",
						Caption:           "Carousel breakdown",
						Permalink:         "https://instagram.com/p/def",
						Reach:             4000,
						TotalInteractions: 200, // 5%
					},
				},
			},
			{
				Account: analytics.AccountTarget{
					AccountID: "acc_th",
					Handle:    "example_th",
					Platform:  analytics.PlatformThreads,
				},
				FollowersCount: 75, // < 100 followers -> privacy floor note!
				MediaCount:     15,
				Posts30d: []analytics.MediaMetric{
					{
						ID:                "th_post_1",
						Platform:          analytics.PlatformThreads,
						MediaType:         "TEXT",
						Caption:           "Threads viral insight",
						Permalink:         "https://threads.net/@example_th/post/123",
						Views:             2000,
						TotalInteractions: 240, // 12%
					},
				},
			},
		},
		IncludeMarkdown: true,
	})

	if kit.TotalFollowers != 25075 {
		t.Fatalf("TotalFollowers = %d, want 25075", kit.TotalFollowers)
	}
	if kit.TotalMediaCount != 195 {
		t.Fatalf("TotalMediaCount = %d, want 195", kit.TotalMediaCount)
	}
	if len(kit.Accounts) != 2 {
		t.Fatalf("Accounts len = %d, want 2", len(kit.Accounts))
	}

	// IG demographics trimmed to top-3 per breakdown, sorted descending.
	igDemo := kit.Accounts[0].Demographics
	if igDemo == nil || len(igDemo.Age) != 3 || igDemo.Age[0].Key != "25-34" {
		t.Fatalf("IG top-3 age = %+v, want 3 buckets starting with 25-34", igDemo)
	}
	if len(igDemo.Country) != 3 || igDemo.Country[0].Key != "US" {
		t.Fatalf("IG top-3 country = %+v, want 3 buckets starting with US", igDemo.Country)
	}

	// Threads account (<100 followers) has non-fatal privacy floor note.
	thDemo := kit.Accounts[1].Demographics
	if thDemo == nil || thDemo.PrivacyFloorNote == "" {
		t.Fatalf("Threads <100 followers expected non-empty PrivacyFloorNote, got %+v", thDemo)
	}

	// Combined TopPosts deduplicates ig_reel_1 and ranks: ig_reel_1 (15%) > th_post_1 (12%) > ig_img_2 (5%).
	if len(kit.TopPosts) != 3 {
		t.Fatalf("TopPosts len = %d, want 3", len(kit.TopPosts))
	}
	if kit.TopPosts[0].ID != "ig_reel_1" || kit.TopPosts[1].ID != "th_post_1" || kit.TopPosts[2].ID != "ig_img_2" {
		t.Fatalf("TopPosts order = [%s, %s, %s], want [ig_reel_1, th_post_1, ig_img_2]",
			kit.TopPosts[0].ID, kit.TopPosts[1].ID, kit.TopPosts[2].ID)
	}

	// Markdown includes both accounts, privacy floor note, sanitized caption, and permalinks.
	if kit.Markdown == "" {
		t.Fatalf("expected rendered Markdown")
	}
	for _, want := range []string{"@example_ig", "@example_th", "at least 100 followers", "https://instagram.com/reel/abc", "https://threads.net/@example_th/post/123"} {
		if !strings.Contains(kit.Markdown, want) {
			t.Errorf("Markdown missing %q:\n%s", want, kit.Markdown)
		}
	}
	if strings.Contains(kit.Markdown, "<script>") {
		t.Fatalf("Markdown contains raw <script>:\n%s", kit.Markdown)
	}
}
