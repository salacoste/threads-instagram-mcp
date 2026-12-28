-- +goose Up

CREATE TABLE vault_items (
    name       TEXT PRIMARY KEY,
    ct         BYTEA NOT NULL,
    kek_id     TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE oauth_states (
    state        TEXT PRIMARY KEY,
    principal_id TEXT NOT NULL,
    app_id       TEXT NOT NULL,
    redirect_uri TEXT NOT NULL,
    verifier     TEXT NOT NULL DEFAULT '',
    expires_at   TEXT NOT NULL,
    used_at      TEXT NOT NULL DEFAULT ''
);

ALTER TABLE tokens
    ADD CONSTRAINT chk_tokens_source CHECK (source IN ('oauth', 'imported'));

ALTER TABLE accounts ADD COLUMN grant_expires_at TEXT NOT NULL DEFAULT '';

CREATE UNIQUE INDEX idx_accounts_default
    ON accounts(principal_id, platform)
    WHERE is_default = 1 AND status != 'disconnected';

-- +goose Down

DROP INDEX IF EXISTS idx_accounts_default;
ALTER TABLE accounts DROP COLUMN IF EXISTS grant_expires_at;
ALTER TABLE tokens DROP CONSTRAINT IF EXISTS chk_tokens_source;
DROP TABLE IF EXISTS oauth_states;
DROP TABLE IF EXISTS vault_items;
