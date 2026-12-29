// Package intel implements official-API competitor watchlists, non-starvation
// quota-guarded longitudinal sync, competitor & own-account benchmarking,
// inspiration swipe-file persistence, and 30d/90d retention pruning (EPIC-33).
package intel

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
)

const (
	// PlatformInstagram identifies Instagram Business Discovery watchlists & inspirations.
	PlatformInstagram = "instagram"
	// PlatformThreads identifies Threads Profile Lookup watchlists & inspirations.
	PlatformThreads = "threads"

	// Watchlist statuses.
	StatusActive = "active"
	StatusPaused = "paused"
	StatusError  = "error"

	// Watchlist cadence & cap constants.
	DefaultCadenceHours             = 24
	MinCadenceHours                 = 6
	MaxCadenceHours                 = 168
	MaxActiveWatchlistsPerPrincipal = 25

	// Background sync concurrency & job kind.
	MaxConcurrentIntelJobs = 2
	JobKindWatchlistPoll   = jobs.Kind("intel_watchlist_poll")

	// Quota guard non-starvation defaults.
	BucketProfileLookup              = domain.Bucket("profile_lookup")
	DefaultThreadsProfileLookupLimit = 1000
	IGUsageDeferThresholdPct         = 60
	IGUsageDeferDelay                = 15 * time.Minute
	ThreadsProfileLookupDeferPct     = 70
	ThreadsProfileLookupDeferDelay   = time.Hour

	// Retention defaults (STORY-33-03).
	DefaultTextRetentionTTL     = 30 * 24 * time.Hour
	DefaultSnapshotRetentionTTL = 90 * 24 * time.Hour
	DefaultInspirationTTL       = 180 * 24 * time.Hour

	// Pagination & tag limits.
	DefaultListLimit  = 25
	MaxListLimit      = 100
	MaxInspirationTag = 10

	// Audit actions.
	ActWatchlistAdd    = "intel.watchlist_add"
	ActWatchlistRemove = "intel.watchlist_remove"
)

var usernamePattern = regexp.MustCompile(`^[a-z0-9._]{1,30}$`)

// AuditAppender is the narrow port satisfied by *audit.Log.
type AuditAppender interface {
	Append(ctx context.Context, e audit.Entry) (int64, error)
}

// NormalizeUsername trims whitespace, strips a single leading '@', lowercases,
// and validates against ^[a-z0-9._]{1,30}$.
func NormalizeUsername(raw string) (string, error) {
	u := strings.TrimSpace(raw)
	u = strings.TrimPrefix(u, "@")
	u = strings.ToLower(strings.TrimSpace(u))
	if !usernamePattern.MatchString(u) {
		return "", errs.InvalidArgument("target_username", "username must match ^[a-z0-9._]{1,30}$ (optional leading '@')")
	}
	return u, nil
}

// ValidPlatform reports whether p is a supported intel platform ("instagram" or "threads").
func ValidPlatform(p string) bool {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case PlatformInstagram, PlatformThreads:
		return true
	default:
		return false
	}
}

// Watchlist represents one principal-scoped competitor watchlist row.
type Watchlist struct {
	ID             string    `json:"id"`
	PrincipalID    string    `json:"principal_id"`
	AccountID      string    `json:"account_id"`
	Platform       string    `json:"platform"`
	TargetUsername string    `json:"target_username"`
	Status         string    `json:"status"`
	CadenceHours   int       `json:"cadence_hours"`
	LastSyncedAt   time.Time `json:"last_synced_at,omitempty"`
	NextSyncAt     time.Time `json:"next_sync_at,omitempty"`
	LastError      string    `json:"last_error,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// SnapshotMetrics holds numeric aggregates retained up to 90 days even after text scrubbing.
type SnapshotMetrics struct {
	FollowsCount       int            `json:"follows_count,omitempty"`
	AvgLikes           float64        `json:"avg_likes,omitempty"`
	AvgComments        float64        `json:"avg_comments,omitempty"`
	Likes7d            int            `json:"likes_7d,omitempty"`
	Replies7d          int            `json:"replies_7d,omitempty"`
	Reposts7d          int            `json:"reposts_7d,omitempty"`
	Quotes7d           int            `json:"quotes_7d,omitempty"`
	Views7d            int            `json:"views_7d,omitempty"`
	PostsPerWeek       float64        `json:"posts_per_week,omitempty"`
	FormatMix          map[string]int `json:"format_mix,omitempty"`
	PartialLikesHidden bool           `json:"partial_likes_hidden,omitempty"`
}

// ProfileText holds untrusted competitor profile text (scrubbed after 30 days).
type ProfileText struct {
	Username          string `json:"username,omitempty"`
	Name              string `json:"name,omitempty"`
	Biography         string `json:"biography,omitempty"`
	Website           string `json:"website,omitempty"`
	ProfilePictureURL string `json:"profile_picture_url,omitempty"`
}

// RecentPost holds one untrusted public competitor post sample (scrubbed after 30 days).
type RecentPost struct {
	ID               string    `json:"id"`
	MediaType        string    `json:"media_type,omitempty"`
	MediaProductType string    `json:"media_product_type,omitempty"`
	Caption          string    `json:"caption,omitempty"`
	Permalink        string    `json:"permalink,omitempty"`
	Timestamp        time.Time `json:"timestamp,omitempty"`
	LikeCount        *int      `json:"like_count,omitempty"`
	CommentsCount    *int      `json:"comments_count,omitempty"`
	ViewsCount       *int      `json:"views_count,omitempty"`
	RepliesCount     *int      `json:"replies_count,omitempty"`
	RepostsCount     *int      `json:"reposts_count,omitempty"`
	QuotesCount      *int      `json:"quotes_count,omitempty"`
}

// Snapshot is one longitudinal competitor observation persisted in competitor_snapshots.
type Snapshot struct {
	ID             string          `json:"id"`
	WatchlistID    string          `json:"watchlist_id"`
	PrincipalID    string          `json:"principal_id"`
	CapturedAt     time.Time       `json:"captured_at"`
	FollowersCount int             `json:"followers_count"`
	MediaCount     int             `json:"media_count"`
	Metrics        SnapshotMetrics `json:"metrics"`
	ProfileText    ProfileText     `json:"profile_text"`
	RecentPosts    []RecentPost    `json:"recent_posts"`
	FallbackUsed   bool            `json:"fallback_used,omitempty"`
	TextScrubbedAt time.Time       `json:"text_scrubbed_at,omitempty"`
}

// InspirationItem is one principal-scoped swipe-file entry persisted in inspiration_items.
type InspirationItem struct {
	ID             string         `json:"id"`
	PrincipalID    string         `json:"principal_id"`
	Platform       string         `json:"platform"`
	URL            string         `json:"url,omitempty"`
	AuthorUsername string         `json:"author_username,omitempty"`
	Title          string         `json:"title,omitempty"`
	Notes          string         `json:"notes,omitempty"`
	Tags           []string       `json:"tags"`
	OEmbedMeta     map[string]any `json:"oembed_meta,omitempty"`
	OEmbedEnriched bool           `json:"oembed_enriched"`
	Pinned         bool           `json:"pinned"`
	ExpiresAt      time.Time      `json:"expires_at,omitempty"`
	CreatedAt      time.Time      `json:"created_at"`
	UpdatedAt      time.Time      `json:"updated_at"`
}

// ListWatchlistsQuery filters competitor watchlists for a principal.
type ListWatchlistsQuery struct {
	PrincipalID string
	Platform    string
	Status      string
	AccountID   string
}

// ListInspirationsQuery filters swipe-file inspiration items for a principal.
type ListInspirationsQuery struct {
	PrincipalID string
	Platform    string
	Tag         string
	Pinned      *bool
	Limit       int
	Cursor      string
}

// InspirationPage is a cursor-paginated slice of inspiration items.
type InspirationPage struct {
	Items      []InspirationItem
	NextCursor string
}
