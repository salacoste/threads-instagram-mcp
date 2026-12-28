-- +goose Up

CREATE TABLE vault_items (
    name       TEXT PRIMARY KEY,
    ct         BLOB NOT NULL,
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

-- +goose StatementBegin
CREATE TRIGGER trg_tokens_source_insert
BEFORE INSERT ON tokens
FOR EACH ROW
WHEN NEW.source NOT IN ('oauth', 'imported')
BEGIN
    SELECT RAISE(ABORT, 'CHECK constraint failed: tokens.source');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_tokens_source_update
BEFORE UPDATE OF source ON tokens
FOR EACH ROW
WHEN NEW.source NOT IN ('oauth', 'imported')
BEGIN
    SELECT RAISE(ABORT, 'CHECK constraint failed: tokens.source');
END;
-- +goose StatementEnd

ALTER TABLE accounts ADD COLUMN grant_expires_at TEXT NOT NULL DEFAULT '';

CREATE UNIQUE INDEX idx_accounts_default
    ON accounts(principal_id, platform)
    WHERE is_default = 1 AND status != 'disconnected';

-- +goose Down

DROP INDEX IF EXISTS idx_accounts_default;
ALTER TABLE accounts DROP COLUMN grant_expires_at;
DROP TRIGGER IF EXISTS trg_tokens_source_update;
DROP TRIGGER IF EXISTS trg_tokens_source_insert;
DROP TABLE IF EXISTS oauth_states;
DROP TABLE IF EXISTS vault_items;
