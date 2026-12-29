package quota_test

import (
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
)

// T-08-01-1
// FR-060 AC1
func TestDefaultLimits_Table(t *testing.T) {
	if quota.Window != 24*time.Hour {
		t.Fatalf("quota.Window = %v, want 24h", quota.Window)
	}

	want := []struct {
		bucket domain.Bucket
		limit  int
	}{
		{domain.BucketPosts, 250},
		{domain.BucketReplies, 1000},
		{domain.BucketDeletes, 100},
		{domain.BucketLocationSearch, 500},
		{domain.BucketKeywordSearch, 2200},
		{domain.BucketProfileLookup, 1000},
	}

	if len(quota.DefaultLimits) != len(want) {
		t.Fatalf("len(DefaultLimits) = %d, want %d (%+v)", len(quota.DefaultLimits), len(want), quota.DefaultLimits)
	}

	for _, tc := range want {
		got, ok := quota.DefaultLimits[tc.bucket]
		if !ok {
			t.Errorf("DefaultLimits missing bucket %q", tc.bucket)
			continue
		}
		if got != tc.limit {
			t.Errorf("DefaultLimits[%q] = %d, want %d", tc.bucket, got, tc.limit)
		}
	}
}
