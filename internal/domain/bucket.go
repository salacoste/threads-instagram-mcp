package domain

// Bucket identifies a Meta quota ledger bucket (STORY-08-01).
type Bucket string

const (
	BucketPosts          Bucket = "posts"
	BucketReplies        Bucket = "replies"
	BucketDeletes        Bucket = "deletes"
	BucketLocationSearch Bucket = "location_search"
	BucketKeywordSearch  Bucket = "keyword_search"
	BucketIGPosts        Bucket = "ig_posts"
)

// String returns the bucket name.
func (b Bucket) String() string { return string(b) }

// Valid reports whether b is a defined quota bucket.
func (b Bucket) Valid() bool {
	switch b {
	case BucketPosts,
		BucketReplies,
		BucketDeletes,
		BucketLocationSearch,
		BucketKeywordSearch,
		BucketIGPosts:
		return true
	default:
		return false
	}
}

// AllBuckets returns all defined Threads quota buckets.
func AllBuckets() []Bucket {
	return []Bucket{
		BucketPosts,
		BucketReplies,
		BucketDeletes,
		BucketLocationSearch,
		BucketKeywordSearch,
	}
}
