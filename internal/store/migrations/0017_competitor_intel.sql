-- +goose Up

CREATE TABLE competitor_watchlists (
    id              TEXT PRIMARY KEY,
    principal_id    TEXT NOT NULL,
    account_id      TEXT NOT NULL,
    platform        TEXT NOT NULL,
    target_username TEXT NOT NULL,
    status          TEXT NOT NULL DEFAULT 'active',
    cadence_hours   INTEGER NOT NULL DEFAULT 24,
    last_synced_at  TEXT NOT NULL DEFAULT '',
    next_sync_at    TEXT NOT NULL DEFAULT '',
    last_error      TEXT NOT NULL DEFAULT '',
    created_at      TEXT NOT NULL,
    updated_at      TEXT NOT NULL,
    UNIQUE(principal_id, platform, target_username)
);

CREATE INDEX IF NOT EXISTS idx_competitor_watchlists_due
    ON competitor_watchlists(status, next_sync_at);

CREATE INDEX IF NOT EXISTS idx_competitor_watchlists_principal
    ON competitor_watchlists(principal_id, platform, status);

CREATE INDEX IF NOT EXISTS idx_competitor_watchlists_account
    ON competitor_watchlists(account_id, status);

CREATE TABLE competitor_snapshots (
    id                TEXT PRIMARY KEY,
    watchlist_id      TEXT NOT NULL REFERENCES competitor_watchlists(id) ON DELETE CASCADE,
    principal_id      TEXT NOT NULL,
    captured_at       TEXT NOT NULL,
    followers_count   INTEGER NOT NULL DEFAULT 0,
    media_count       INTEGER NOT NULL DEFAULT 0,
    metrics_json      TEXT NOT NULL DEFAULT '{}',
    profile_text_json TEXT NOT NULL DEFAULT '{}',
    recent_posts_json TEXT NOT NULL DEFAULT '[]',
    fallback_used     INTEGER NOT NULL DEFAULT 0,
    text_scrubbed_at  TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_competitor_snapshots_lookup
    ON competitor_snapshots(principal_id, watchlist_id, captured_at DESC);

CREATE INDEX IF NOT EXISTS idx_competitor_snapshots_prune
    ON competitor_snapshots(captured_at);

CREATE TABLE inspiration_items (
    id               TEXT PRIMARY KEY,
    principal_id     TEXT NOT NULL,
    platform         TEXT NOT NULL,
    url              TEXT NOT NULL DEFAULT '',
    author_username  TEXT NOT NULL DEFAULT '',
    title            TEXT NOT NULL DEFAULT '',
    notes            TEXT NOT NULL DEFAULT '',
    tags_json        TEXT NOT NULL DEFAULT '[]',
    oembed_meta_json TEXT NOT NULL DEFAULT '{}',
    oembed_enriched  INTEGER NOT NULL DEFAULT 0,
    pinned           INTEGER NOT NULL DEFAULT 0,
    expires_at       TEXT NOT NULL DEFAULT '',
    created_at       TEXT NOT NULL,
    updated_at       TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_inspiration_items_principal
    ON inspiration_items(principal_id, platform, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_inspiration_items_expires
    ON inspiration_items(pinned, expires_at);

-- +goose Down

DROP INDEX IF EXISTS idx_inspiration_items_expires;
DROP INDEX IF EXISTS idx_inspiration_items_principal;
DROP TABLE IF EXISTS inspiration_items;
DROP INDEX IF EXISTS idx_competitor_snapshots_prune;
DROP INDEX IF EXISTS idx_competitor_snapshots_lookup;
DROP TABLE IF EXISTS competitor_snapshots;
DROP INDEX IF EXISTS idx_competitor_watchlists_account;
DROP INDEX IF EXISTS idx_competitor_watchlists_principal;
DROP INDEX IF EXISTS idx_competitor_watchlists_due;
DROP TABLE IF EXISTS competitor_watchlists;
