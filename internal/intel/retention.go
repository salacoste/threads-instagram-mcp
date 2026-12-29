package intel

import (
	"context"
	"fmt"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// RetentionConfig controls competitor snapshot text scrubbing and hard deletion TTLs.
type RetentionConfig struct {
	TextTTL     time.Duration
	SnapshotTTL time.Duration
}

// DefaultRetentionConfig returns the standard GDPR/CCPA retention policy:
// 30 days for untrusted snapshot text payloads and 90 days for numeric snapshot rows.
func DefaultRetentionConfig() RetentionConfig {
	return RetentionConfig{
		TextTTL:     DefaultTextRetentionTTL,
		SnapshotTTL: DefaultSnapshotRetentionTTL,
	}
}

// RetentionStats summarizes rows scrubbed or deleted during one retention pass.
type RetentionStats struct {
	SnapshotsScrubbed   int64 `json:"snapshots_scrubbed"`
	SnapshotsDeleted    int64 `json:"snapshots_deleted"`
	InspirationsDeleted int64 `json:"inspirations_deleted"`
}

// PruneRetention applies the default 30d text scrub / 90d snapshot delete / expired
// non-pinned inspiration pruning policy at now.
func PruneRetention(ctx context.Context, db *store.DB, now time.Time) (RetentionStats, error) {
	return PruneRetentionWithConfig(ctx, db, now, DefaultRetentionConfig())
}

// PruneRetentionWithConfig executes the three-stage intel retention pass:
//  1. Day 30+: scrub competitor_snapshots.{profile_text_json, recent_posts_json} to '{}'/'[]'
//     and set text_scrubbed_at while preserving numeric followers_count, media_count, metrics_json.
//  2. Day 90+: hard-delete competitor_snapshots rows older than SnapshotTTL.
//  3. Delete expired non-pinned inspiration_items (pinned = 0 AND expires_at != '' AND expires_at < now),
//     always preserving pinned = 1 rows.
func PruneRetentionWithConfig(ctx context.Context, db *store.DB, now time.Time, cfg RetentionConfig) (RetentionStats, error) {
	if db == nil || db.SQL() == nil {
		return RetentionStats{}, errs.New(errs.CodeInternal, "intel retention db is nil")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()

	var stats RetentionStats

	if cfg.TextTTL > 0 {
		textCutoff := formatTime(now.Add(-cfg.TextTTL))
		res, err := db.SQL().ExecContext(ctx, `
UPDATE competitor_snapshots
SET profile_text_json = '{}',
    recent_posts_json = '[]',
    text_scrubbed_at = ?
WHERE captured_at < ? AND text_scrubbed_at = ''`,
			formatTime(now), textCutoff,
		)
		if err != nil {
			return stats, fmt.Errorf("intel: scrub competitor_snapshots text: %w", err)
		}
		stats.SnapshotsScrubbed, _ = res.RowsAffected()
	}

	if cfg.SnapshotTTL > 0 {
		deleteCutoff := formatTime(now.Add(-cfg.SnapshotTTL))
		res, err := db.SQL().ExecContext(ctx, `
DELETE FROM competitor_snapshots
WHERE captured_at < ?`,
			deleteCutoff,
		)
		if err != nil {
			return stats, fmt.Errorf("intel: delete expired competitor_snapshots: %w", err)
		}
		stats.SnapshotsDeleted, _ = res.RowsAffected()
	}

	res, err := db.SQL().ExecContext(ctx, `
DELETE FROM inspiration_items
WHERE pinned = 0 AND expires_at != '' AND expires_at < ?`,
		formatTime(now),
	)
	if err != nil {
		return stats, fmt.Errorf("intel: delete expired inspiration_items: %w", err)
	}
	stats.InspirationsDeleted, _ = res.RowsAffected()

	return stats, nil
}
