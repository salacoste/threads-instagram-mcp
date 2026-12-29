// Package quota implements the local rolling 24-hour Meta quota ledger (STORY-08-01).
package quota

import (
	"maps"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
)

// Window is the rolling 24-hour quota window (FR-060 AC1, AC2).
// Entries are counted in the half-open interval (now-Window, now]; an entry
// exactly Window old has expired.
const Window = 24 * time.Hour

// BucketIGPosts identifies the Instagram content publishing quota bucket (STORY-16-05).
// Its limit and window are always read from Meta's content_publishing_limit snapshot,
// never from DefaultLimits.
const BucketIGPosts = domain.BucketIGPosts

// Limits maps each quota bucket to its per-account rolling 24-hour limit.
type Limits map[domain.Bucket]int

// DefaultLimits holds the Meta rolling 24-hour per-account limits (FR-060 AC1).
// keyword_search is counter-only (FR-023 AC3): it never blocks and never takes reservations.
var DefaultLimits = Limits{
	domain.BucketPosts:          250,
	domain.BucketReplies:        1000,
	domain.BucketDeletes:        100,
	domain.BucketLocationSearch: 500,
	domain.BucketKeywordSearch:  2200,
	domain.BucketProfileLookup:  1000,
}

func cloneLimits(src Limits) Limits {
	if src == nil {
		src = DefaultLimits
	}
	dst := make(Limits, len(src))
	maps.Copy(dst, src)
	return dst
}
