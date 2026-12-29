-- +goose Up

CREATE TABLE trend_radars (
    id                    TEXT PRIMARY KEY,
    principal_id          TEXT NOT NULL,
    account_id            TEXT NOT NULL,
    platform              TEXT NOT NULL,
    kind                  TEXT NOT NULL,
    query                 TEXT NOT NULL,
    search_mode           TEXT NOT NULL DEFAULT 'top',
    poll_interval_hours   INTEGER NOT NULL DEFAULT 24,
    status                TEXT NOT NULL DEFAULT 'active',
    resolved_hashtag_id   TEXT NOT NULL DEFAULT '',
    resolved_hashtag_at   TEXT NOT NULL DEFAULT '',
    last_polled_at        TEXT NOT NULL DEFAULT '',
    last_summary_json     TEXT NOT NULL DEFAULT '{}',
    last_items_json       TEXT NOT NULL DEFAULT '[]',
    last_items_updated_at TEXT NOT NULL DEFAULT '',
    created_at            TEXT NOT NULL,
    updated_at            TEXT NOT NULL,
    UNIQUE(principal_id, platform, kind, query)
);

CREATE INDEX IF NOT EXISTS idx_trend_radars_principal
    ON trend_radars(principal_id, platform, status);

CREATE INDEX IF NOT EXISTS idx_trend_radars_account
    ON trend_radars(account_id, status);

CREATE INDEX IF NOT EXISTS idx_trend_radars_items_prune
    ON trend_radars(last_items_updated_at);

-- +goose Down

DROP INDEX IF EXISTS idx_trend_radars_items_prune;
DROP INDEX IF EXISTS idx_trend_radars_account;
DROP INDEX IF EXISTS idx_trend_radars_principal;
DROP TABLE IF EXISTS trend_radars;
