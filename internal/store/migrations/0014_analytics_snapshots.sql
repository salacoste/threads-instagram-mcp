-- +goose Up

CREATE TABLE analytics_snapshots (
    id                  TEXT PRIMARY KEY,
    principal_id        TEXT NOT NULL,
    account_id          TEXT NOT NULL,
    platform            TEXT NOT NULL,
    captured_at         TEXT NOT NULL,
    followers_count     INTEGER NOT NULL DEFAULT 0,
    media_count         INTEGER NOT NULL DEFAULT 0,
    period_metrics_json TEXT NOT NULL DEFAULT '{}',
    media_metrics_json  TEXT NOT NULL DEFAULT '[]'
);

CREATE INDEX IF NOT EXISTS idx_analytics_snapshots_lookup
    ON analytics_snapshots(principal_id, account_id, platform, captured_at DESC);

-- +goose Down

DROP INDEX IF EXISTS idx_analytics_snapshots_lookup;
DROP TABLE IF EXISTS analytics_snapshots;
