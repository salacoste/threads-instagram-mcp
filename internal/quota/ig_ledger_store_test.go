package quota_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func seedIGSnapshot(t *testing.T, db *testkit.DB, acct string, at time.Time, total, durationSec, usage int) {
	t.Helper()
	cfg := fmt.Sprintf(`{"config":{"quota_total":%d,"quota_duration":%d},"quota_usage":%d}`, total, durationSec, usage)
	seedSnapshotRow(t, db, acct, domain.BucketIGPosts, at, usage, cfg)
}

// T-16-05-2
// FR-113 AC1
func TestLedger_IGBucketIsolatedFromThreads(t *testing.T) {
	ctx := context.Background()
	l, db, clk := newTestLedger(t)

	// Without a snapshot, IG bucket returns unavailable (retryable: true) and never invents a limit.
	if _, err := l.Reserve(ctx, "ig_acc", quota.BucketIGPosts, "op_no_snap"); err == nil {
		t.Fatal("Reserve without IG snapshot = nil, want unavailable")
	} else if e, ok := errs.As(err); !ok || e.Code != errs.CodeUnavailable || !e.Retryable {
		t.Fatalf("Reserve without IG snapshot = %v, want CodeUnavailable (retryable=true)", err)
	}

	seedIGSnapshot(t, db, "ig_acc", clk.Now(), 50, 86400, 0)

	// Fill Threads posts bucket on th_acc to 250 and also record counter buckets on th_acc.
	seedCommittedPosts(t, l, "th_acc", 250)
	if err := l.Record(ctx, "th_acc", domain.BucketKeywordSearch); err != nil {
		t.Fatalf("Record(keyword_search): %v", err)
	}
	if err := l.Record(ctx, "th_acc", domain.BucketLocationSearch); err != nil {
		t.Fatalf("Record(location_search): %v", err)
	}

	// Also reserve in Threads BucketPosts on the same account ID to prove cross-bucket isolation.
	if _, err := l.Reserve(ctx, "ig_acc", domain.BucketPosts, "op_th_on_ig_id"); err != nil {
		t.Fatalf("Reserve(BucketPosts on ig_acc): %v", err)
	}

	// IG bucket on ig_acc must still have 0 used and 50 remaining.
	igUsage, err := l.Usage(ctx, "ig_acc", quota.BucketIGPosts)
	if err != nil {
		t.Fatalf("Usage(ig_acc, ig_posts): %v", err)
	}
	if igUsage.Used != 0 || igUsage.Limit != 50 || igUsage.Remaining != 50 {
		t.Errorf("IG usage = %+v, want Used=0 Limit=50 Remaining=50", igUsage)
	}

	// Reserve + commit 3 units on ig_acc in BucketIGPosts.
	for i := 0; i < 3; i++ {
		id, err := l.Reserve(ctx, "ig_acc", quota.BucketIGPosts, fmt.Sprintf("op_ig_%d", i))
		if err != nil {
			t.Fatalf("Reserve IG #%d: %v", i, err)
		}
		if err := l.Commit(ctx, id); err != nil {
			t.Fatalf("Commit IG #%d: %v", i, err)
		}
	}

	// Threads posts on th_acc stays 250/250 and on ig_acc stays 1/250.
	thUsage, err := l.Usage(ctx, "th_acc", domain.BucketPosts)
	if err != nil {
		t.Fatalf("Usage(th_acc, posts): %v", err)
	}
	if thUsage.Used != 250 || thUsage.Remaining != 0 {
		t.Errorf("th_acc posts usage = %+v, want Used=250 Remaining=0", thUsage)
	}
	igPostsOnThreadsBucket, err := l.Usage(ctx, "ig_acc", domain.BucketPosts)
	if err != nil {
		t.Fatalf("Usage(ig_acc, posts): %v", err)
	}
	if igPostsOnThreadsBucket.Used != 1 || igPostsOnThreadsBucket.Limit != 250 {
		t.Errorf("ig_acc BucketPosts usage = %+v, want Used=1 Limit=250", igPostsOnThreadsBucket)
	}

	// Counter-only Record must be rejected for BucketIGPosts.
	if err := l.Record(ctx, "ig_acc", quota.BucketIGPosts); !errors.Is(err, quota.ErrNotCounterBucket) {
		t.Errorf("Record(ig_posts) = %v, want ErrNotCounterBucket", err)
	}
}

// T-16-05-3
// FR-113 AC1
func TestLedger_IGLimitFromSnapshot(t *testing.T) {
	ctx := context.Background()
	l, db, clk := newTestLedger(t)

	// Step 1: snapshot with quota_total = 50.
	seedIGSnapshot(t, db, "ig_acc", clk.Now(), 50, 86400, 0)

	for i := 0; i < 49; i++ {
		id, err := l.Reserve(ctx, "ig_acc", quota.BucketIGPosts, fmt.Sprintf("op_50_%02d", i))
		if err != nil {
			t.Fatalf("Reserve #%d at <49/50: %v", i, err)
		}
		if err := l.Commit(ctx, id); err != nil {
			t.Fatalf("Commit #%d: %v", i, err)
		}
		clk.Advance(time.Millisecond)
	}

	// Reserve at 49/50 succeeds.
	id50, err := l.Reserve(ctx, "ig_acc", quota.BucketIGPosts, "op_50_49")
	if err != nil {
		t.Fatalf("Reserve at 49/50 = %v, want nil", err)
	}
	if err := l.Commit(ctx, id50); err != nil {
		t.Fatalf("Commit 50th: %v", err)
	}

	// Reserve at 50/50 fails with BucketFull(Limit=50).
	_, err = l.Reserve(ctx, "ig_acc", quota.BucketIGPosts, "op_50_50")
	var bf *quota.BucketFull
	if !errors.As(err, &bf) {
		t.Fatalf("Reserve at 50/50 = %v, want *quota.BucketFull", err)
	}
	if bf.Bucket != quota.BucketIGPosts || bf.Limit != 50 {
		t.Errorf("BucketFull = %+v, want Bucket=ig_posts Limit=50", bf)
	}

	// Step 2: newer snapshot raises quota_total to 100.
	clk.Advance(time.Minute)
	seedIGSnapshot(t, db, "ig_acc", clk.Now(), 100, 86400, 50)

	id51, err := l.Reserve(ctx, "ig_acc", quota.BucketIGPosts, "op_100_51")
	if err != nil {
		t.Fatalf("Reserve after snapshot 100 = %v, want nil", err)
	}
	if err := l.Commit(ctx, id51); err != nil {
		t.Fatalf("Commit 51st: %v", err)
	}

	u, err := l.Usage(ctx, "ig_acc", quota.BucketIGPosts)
	if err != nil {
		t.Fatalf("Usage after snapshot 100: %v", err)
	}
	if u.Used != 51 || u.Limit != 100 || u.Remaining != 49 {
		t.Errorf("Usage = %+v, want Used=51 Limit=100 Remaining=49", u)
	}

	// Step 3: table test verifying window duration comes from snapshot config.quota_duration.
	cases := []struct {
		name        string
		quotaTotal  int
		durationSec int
		advance     time.Duration
		wantUsed    int
	}{
		{name: "limit50-30m-window-active", quotaTotal: 50, durationSec: 3600, advance: 30 * time.Minute, wantUsed: 1},
		{name: "limit100-1h-window-expired", quotaTotal: 100, durationSec: 3600, advance: 61 * time.Minute, wantUsed: 0},
	}
	for idx, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			acct := fmt.Sprintf("ig_win_%d", idx)
			seedIGSnapshot(t, db, acct, clk.Now(), tc.quotaTotal, tc.durationSec, 0)
			resID, err := l.Reserve(ctx, acct, quota.BucketIGPosts, "op_w")
			if err != nil {
				t.Fatalf("Reserve: %v", err)
			}
			if err := l.Commit(ctx, resID); err != nil {
				t.Fatalf("Commit: %v", err)
			}
			clk.Advance(tc.advance)
			got, err := l.Usage(ctx, acct, quota.BucketIGPosts)
			if err != nil {
				t.Fatalf("Usage: %v", err)
			}
			if got.Used != tc.wantUsed || got.Limit != tc.quotaTotal {
				t.Errorf("Usage = %+v, want Used=%d Limit=%d", got, tc.wantUsed, tc.quotaTotal)
			}
		})
	}
}
