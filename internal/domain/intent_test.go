package domain_test

import (
	"reflect"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
)

// T-05-01-3
// FR-031 AC1
func TestIntent_ClosedSumType(t *testing.T) {
	intentType := reflect.TypeOf((*domain.Intent)(nil)).Elem()
	hasUnexported := false
	for i := 0; i < intentType.NumMethod(); i++ {
		if intentType.Method(i).PkgPath != "" {
			hasUnexported = true
			break
		}
	}
	if !hasUnexported {
		t.Fatalf("domain.Intent has no unexported marker method; external packages could implement it")
	}

	intents := []domain.Intent{
		domain.PostIntent{},
		domain.ReplyIntent{},
		domain.RepostIntent{},
		domain.ChainIntent{},
		domain.DisconnectIntent{},
		domain.HideReplyIntent{},
		domain.UnhideReplyIntent{},
		domain.DeletePostIntent{},
		domain.ReviewReplyIntent{},
	}

	seen := make(map[domain.Kind]bool, len(intents)+1)
	for _, in := range intents {
		k := in.Kind()
		if k == "" {
			t.Errorf("%T.Kind() is empty", in)
		}
		if seen[k] {
			t.Errorf("duplicate Kind() %q on %T", k, in)
		}
		seen[k] = true
	}

	quote := domain.PostIntent{QuotePostID: "12345"}
	if quote.Kind() != domain.KindQuote {
		t.Errorf("PostIntent with QuotePostID has Kind() = %q, want %q", quote.Kind(), domain.KindQuote)
	}
	seen[quote.Kind()] = true

	for _, k := range domain.AllKinds() {
		if !seen[k] {
			t.Errorf("AllKinds() entry %q has no covering domain.Intent implementation", k)
		}
	}

	// Verify shared Bucket constants for EPIC-08.
	wantBuckets := map[domain.Bucket]string{
		domain.BucketPosts:          "posts",
		domain.BucketReplies:        "replies",
		domain.BucketDeletes:        "deletes",
		domain.BucketLocationSearch: "location_search",
		domain.BucketKeywordSearch:  "keyword_search",
	}
	gotBuckets := domain.AllBuckets()
	if len(gotBuckets) != len(wantBuckets) {
		t.Fatalf("AllBuckets() has %d buckets, want %d", len(gotBuckets), len(wantBuckets))
	}
	for _, b := range gotBuckets {
		if want, ok := wantBuckets[b]; !ok || string(b) != want {
			t.Errorf("unexpected bucket %q", b)
		}
	}
}
