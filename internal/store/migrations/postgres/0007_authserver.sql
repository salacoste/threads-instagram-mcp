-- +goose Up

ALTER TABLE oauth_clients ADD COLUMN expires_at TEXT NOT NULL DEFAULT '';

ALTER TABLE oauth_codes ADD COLUMN client_id TEXT NOT NULL DEFAULT '';
ALTER TABLE oauth_codes ADD COLUMN redirect_uri TEXT NOT NULL DEFAULT '';
ALTER TABLE oauth_codes ADD COLUMN code_challenge TEXT NOT NULL DEFAULT '';
ALTER TABLE oauth_codes ADD COLUMN family_id TEXT NOT NULL DEFAULT '';
ALTER TABLE oauth_codes ADD COLUMN used_at TEXT NOT NULL DEFAULT '';

ALTER TABLE oauth_tokens ADD COLUMN kind TEXT NOT NULL DEFAULT 'access';
ALTER TABLE oauth_tokens ADD COLUMN client_id TEXT NOT NULL DEFAULT '';
ALTER TABLE oauth_tokens ADD COLUMN family_id TEXT NOT NULL DEFAULT '';
ALTER TABLE oauth_tokens ADD COLUMN family_expires_at TEXT NOT NULL DEFAULT '';
ALTER TABLE oauth_tokens ADD COLUMN used_at TEXT NOT NULL DEFAULT '';
ALTER TABLE oauth_tokens ADD COLUMN revoked_at TEXT NOT NULL DEFAULT '';

CREATE INDEX idx_oauth_tokens_family_id ON oauth_tokens(family_id);

CREATE TABLE as_sessions (
    session_hash TEXT PRIMARY KEY,
    principal_id TEXT NOT NULL,
    subject      TEXT NOT NULL DEFAULT '',
    created_at   TEXT NOT NULL,
    expires_at   TEXT NOT NULL,
    revoked_at   TEXT NOT NULL DEFAULT ''
);

CREATE INDEX idx_as_sessions_principal_id ON as_sessions(principal_id);

CREATE TABLE as_pending_logins (
    state_hash     TEXT PRIMARY KEY,
    client_id      TEXT NOT NULL,
    redirect_uri   TEXT NOT NULL,
    client_state   TEXT NOT NULL DEFAULT '',
    code_challenge TEXT NOT NULL,
    resource       TEXT NOT NULL,
    scope          TEXT NOT NULL DEFAULT '',
    expires_at     TEXT NOT NULL,
    used_at        TEXT NOT NULL DEFAULT ''
);

CREATE UNIQUE INDEX idx_principals_kind_subject
    ON principals(kind, subject)
    WHERE subject != '';

-- +goose Down

DROP INDEX IF EXISTS idx_principals_kind_subject;
DROP TABLE IF EXISTS as_pending_logins;
DROP INDEX IF EXISTS idx_as_sessions_principal_id;
DROP TABLE IF EXISTS as_sessions;
DROP INDEX IF EXISTS idx_oauth_tokens_family_id;

ALTER TABLE oauth_tokens DROP COLUMN IF EXISTS revoked_at;
ALTER TABLE oauth_tokens DROP COLUMN IF EXISTS used_at;
ALTER TABLE oauth_tokens DROP COLUMN IF EXISTS family_expires_at;
ALTER TABLE oauth_tokens DROP COLUMN IF EXISTS family_id;
ALTER TABLE oauth_tokens DROP COLUMN IF EXISTS client_id;
ALTER TABLE oauth_tokens DROP COLUMN IF EXISTS kind;

ALTER TABLE oauth_codes DROP COLUMN IF EXISTS used_at;
ALTER TABLE oauth_codes DROP COLUMN IF EXISTS family_id;
ALTER TABLE oauth_codes DROP COLUMN IF EXISTS code_challenge;
ALTER TABLE oauth_codes DROP COLUMN IF EXISTS redirect_uri;
ALTER TABLE oauth_codes DROP COLUMN IF EXISTS client_id;

ALTER TABLE oauth_clients DROP COLUMN IF EXISTS expires_at;
