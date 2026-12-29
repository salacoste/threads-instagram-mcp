// Package analytics implements longitudinal creator analytics snapshots,
// period-over-period growth reporting, best-time-to-post recommendations,
// and combined brand-sponsorship Media Kits for Threads and Instagram (EPIC-28).
package analytics

import (
	"math"
	"strings"
	"time"
)

const (
	// PlatformThreads identifies Meta Threads analytics records.
	PlatformThreads = "threads"
	// PlatformInstagram identifies Meta Instagram analytics records.
	PlatformInstagram = "instagram"

	// DefaultRecentMedia is the default number of recent media items fetched per snapshot.
	DefaultRecentMedia = 25
	// MaxRecentMedia is the hard cap on recent media items fetched per snapshot.
	MaxRecentMedia = 50

	// MaxMetaConcurrency bounds concurrent per-media Meta insight requests.
	MaxMetaConcurrency = 4

	// DemographicsMinFollowers is Meta's minimum follower threshold for audience demographics.
	DemographicsMinFollowers = 100

	// DefaultTopN is the default number of top/bottom ranked posts returned.
	DefaultTopN = 5
	// MaxTopN is the maximum number of top/bottom ranked posts returned.
	MaxTopN = 20

	// JobKindAnalyticsSnapshot is the persistent background job kind for periodic snapshots.
	JobKindAnalyticsSnapshot = "analytics_snapshot"
)

// AccountTarget identifies a connected Threads or Instagram account for analytics capture or reporting.
type AccountTarget struct {
	AccountID   string `json:"account_id"`
	Handle      string `json:"handle"`
	Platform    string `json:"platform"`
	MetaUserID  string `json:"meta_user_id,omitempty"`
	AuthProfile string `json:"auth_profile,omitempty"`
}

// MediaMetric captures normalized performance metrics for a single Threads post or Instagram media item.
type MediaMetric struct {
	ID                string    `json:"id"`
	Platform          string    `json:"platform,omitempty"`
	MediaType         string    `json:"media_type,omitempty"`
	MediaProductType  string    `json:"media_product_type,omitempty"`
	Caption           string    `json:"caption,omitempty"`
	Permalink         string    `json:"permalink,omitempty"`
	Timestamp         time.Time `json:"timestamp,omitempty"`
	Views             int       `json:"views,omitempty"`
	Reach             int       `json:"reach,omitempty"`
	Likes             int       `json:"likes,omitempty"`
	Comments          int       `json:"comments,omitempty"`
	Replies           int       `json:"replies,omitempty"`
	Reposts           int       `json:"reposts,omitempty"`
	Quotes            int       `json:"quotes,omitempty"`
	Shares            int       `json:"shares,omitempty"`
	Saved             int       `json:"saved,omitempty"`
	TotalInteractions int       `json:"total_interactions,omitempty"`
}

// EffectiveReachOrViews returns the engagement denominator for the media item:
// on Instagram it prefers Reach (falling back to Views); on Threads or unknown platforms
// it prefers Views (falling back to Reach).
func (m MediaMetric) EffectiveReachOrViews() int {
	if strings.EqualFold(m.Platform, PlatformInstagram) {
		if m.Reach > 0 {
			return m.Reach
		}
		if m.Views > 0 {
			return m.Views
		}
		return 0
	}
	if m.Views > 0 {
		return m.Views
	}
	if m.Reach > 0 {
		return m.Reach
	}
	return 0
}

// EffectiveInteractions returns the total interaction count for the media item.
// If TotalInteractions is explicitly populated (> 0), it is returned directly;
// otherwise the individual interaction counters are summed.
func (m MediaMetric) EffectiveInteractions() int {
	if m.TotalInteractions > 0 {
		return m.TotalInteractions
	}
	sum := m.Likes + m.Comments + m.Replies + m.Reposts + m.Quotes + m.Shares + m.Saved
	if sum < 0 {
		return 0
	}
	return sum
}

// EngagementRate returns total_interactions / views_or_reach as a ratio in [0, +inf).
// When the denominator is <= 0 it returns 0.0 and never produces NaN or Inf.
func (m MediaMetric) EngagementRate() float64 {
	return safeRate(m.EffectiveInteractions(), m.EffectiveReachOrViews())
}

// NormalizedFormat returns a canonical uppercase format label (TEXT, IMAGE, VIDEO, REELS, CAROUSEL, STORY, OTHER).
func (m MediaMetric) NormalizedFormat() string {
	prod := strings.ToUpper(strings.TrimSpace(m.MediaProductType))
	mt := strings.ToUpper(strings.TrimSpace(m.MediaType))

	if prod == "REELS" || prod == "REEL" {
		return "REELS"
	}
	if prod == "STORY" || prod == "STORIES" {
		return "STORY"
	}

	switch mt {
	case "TEXT", "TEXT_POST":
		return "TEXT"
	case "IMAGE", "PHOTO":
		return "IMAGE"
	case "REEL", "REELS":
		return "REELS"
	case "VIDEO":
		return "VIDEO"
	case "CAROUSEL", "CAROUSEL_ALBUM":
		return "CAROUSEL"
	case "STORY", "STORIES":
		return "STORY"
	case "":
		return "OTHER"
	default:
		return mt
	}
}

// Snapshot is one persisted longitudinal analytics observation for a single account.
type Snapshot struct {
	ID             string         `json:"id"`
	PrincipalID    string         `json:"principal_id"`
	AccountID      string         `json:"account_id"`
	Platform       string         `json:"platform"`
	CapturedAt     time.Time      `json:"captured_at"`
	FollowersCount int            `json:"followers_count"`
	MediaCount     int            `json:"media_count"`
	PeriodMetrics  map[string]int `json:"period_metrics"`
	MediaMetrics   []MediaMetric  `json:"media_metrics"`
}

// FormatStats summarizes average performance for one content format (e.g. REELS, IMAGE, TEXT).
type FormatStats struct {
	Format            string  `json:"format"`
	Count             int     `json:"count"`
	AvgViewsOrReach   float64 `json:"avg_views_or_reach"`
	AvgInteractions   float64 `json:"avg_interactions"`
	AvgEngagementRate float64 `json:"avg_engagement_rate"`
}

// RankedPost is a single post entry in top/bottom rankings and media kits.
// Caption is always sanitized so untrusted Meta text cannot break Markdown or inject instructions.
type RankedPost struct {
	ID             string  `json:"id"`
	Platform       string  `json:"platform,omitempty"`
	Format         string  `json:"format"`
	Timestamp      string  `json:"timestamp,omitempty"`
	Permalink      string  `json:"permalink,omitempty"`
	Caption        string  `json:"caption,omitempty"`
	ViewsOrReach   int     `json:"views_or_reach"`
	Interactions   int     `json:"interactions"`
	EngagementRate float64 `json:"engagement_rate"`
}

// DemographicBucket is one bucket in an audience demographic breakdown (age, gender, country, city).
type DemographicBucket struct {
	Key      string  `json:"key"`
	Value    int     `json:"value"`
	SharePct float64 `json:"share_pct,omitempty"`
}

// Demographics holds top audience demographic buckets for an account.
type Demographics struct {
	Age              []DemographicBucket `json:"age,omitempty"`
	Gender           []DemographicBucket `json:"gender,omitempty"`
	Country          []DemographicBucket `json:"country,omitempty"`
	City             []DemographicBucket `json:"city,omitempty"`
	PrivacyFloorNote string              `json:"privacy_floor_note,omitempty"`
}

func safeRate(num, den int) float64 {
	if den <= 0 || num <= 0 {
		return 0.0
	}
	v := float64(num) / float64(den)
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0.0
	}
	return round6(v)
}

func safeDeltaPct(current, previous int) float64 {
	if previous <= 0 {
		return 0.0
	}
	v := (float64(current-previous) / float64(previous)) * 100.0
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0.0
	}
	return round4(v)
}

func round4(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0.0
	}
	return math.Round(v*10000) / 10000
}

func round6(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0.0
	}
	return math.Round(v*1000000) / 1000000
}

func isValidPlatform(p string) bool {
	return p == PlatformThreads || p == PlatformInstagram
}
