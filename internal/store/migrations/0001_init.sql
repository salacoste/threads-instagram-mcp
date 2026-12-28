-- +goose Up

CREATE TABLE principals (
    id         TEXT PRIMARY KEY,
    kind       TEXT NOT NULL,
    subject    TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);

CREATE TABLE meta_apps (
    id               TEXT PRIMARY KEY,
    platform         TEXT NOT NULL,
    client_id        TEXT NOT NULL,
    client_secret_ct BLOB NOT NULL,
    redirect_uri     TEXT NOT NULL DEFAULT ''
);

CREATE TABLE accounts (
    id           TEXT PRIMARY KEY,
    principal_id TEXT NOT NULL,
    platform     TEXT NOT NULL,
    meta_user_id TEXT NOT NULL,
    handle       TEXT NOT NULL DEFAULT '',
    auth_profile TEXT NOT NULL DEFAULT '',
    is_default   INTEGER NOT NULL DEFAULT 0,
    status       TEXT NOT NULL DEFAULT 'active',
    UNIQUE(principal_id, platform, meta_user_id)
);

CREATE TABLE tokens (
    account_id   TEXT NOT NULL,
    kind         TEXT NOT NULL,
    ct           BLOB NOT NULL,
    kek_id       TEXT NOT NULL DEFAULT '',
    expires_at   TEXT NOT NULL DEFAULT '',
    refreshed_at TEXT NOT NULL DEFAULT '',
    scopes       TEXT NOT NULL DEFAULT '',
    source       TEXT NOT NULL DEFAULT 'oauth',
    PRIMARY KEY (account_id, kind)
);

CREATE TABLE staged_media (
    id             TEXT PRIMARY KEY,
    principal_id   TEXT NOT NULL,
    host           TEXT NOT NULL DEFAULT '',
    key            TEXT NOT NULL,
    url            TEXT NOT NULL DEFAULT '',
    content_type   TEXT NOT NULL DEFAULT '',
    bytes          INTEGER NOT NULL DEFAULT 0,
    sha256         TEXT NOT NULL DEFAULT '',
    expires_at     TEXT NOT NULL DEFAULT '',
    downloads_left INTEGER NOT NULL DEFAULT 0,
    probe_status   TEXT NOT NULL DEFAULT ''
);

CREATE TABLE operations (
    id                 TEXT PRIMARY KEY,
    principal_id       TEXT NOT NULL,
    account_id         TEXT NOT NULL,
    kind               TEXT NOT NULL,
    phase              TEXT NOT NULL,
    intent_json        TEXT NOT NULL DEFAULT '',
    payload_digest     TEXT NOT NULL DEFAULT '',
    preview_text       TEXT NOT NULL DEFAULT '',
    confirm_channel    TEXT NOT NULL DEFAULT '',
    approved_by        TEXT NOT NULL DEFAULT '',
    approved_at        TEXT NOT NULL DEFAULT '',
    expires_at         TEXT NOT NULL DEFAULT '',
    scheduled_at       TEXT NOT NULL DEFAULT '',
    container_ids_json TEXT NOT NULL DEFAULT '',
    media_id           TEXT NOT NULL DEFAULT '',
    permalink          TEXT NOT NULL DEFAULT '',
    error_json         TEXT NOT NULL DEFAULT '',
    attempts           INTEGER NOT NULL DEFAULT 0,
    version            INTEGER NOT NULL DEFAULT 1,
    created_at         TEXT NOT NULL DEFAULT '',
    updated_at         TEXT NOT NULL DEFAULT ''
);

CREATE INDEX idx_operations_phase_updated_at ON operations(phase, updated_at);

CREATE TABLE operation_events (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    op_id       TEXT NOT NULL REFERENCES operations(id) ON DELETE CASCADE,
    at          TEXT NOT NULL,
    from_phase  TEXT NOT NULL,
    to_phase    TEXT NOT NULL,
    actor       TEXT NOT NULL DEFAULT '',
    detail_json TEXT NOT NULL DEFAULT ''
);

CREATE INDEX idx_operation_events_op_id ON operation_events(op_id);

CREATE TABLE approval_codes (
    op_id      TEXT PRIMARY KEY,
    code_hash  TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    attempts   INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE approval_links (
    token_hash TEXT PRIMARY KEY,
    op_id      TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    used_at    TEXT NOT NULL DEFAULT ''
);

CREATE TABLE quota_ledger (
    id         TEXT PRIMARY KEY,
    account_id TEXT NOT NULL,
    bucket     TEXT NOT NULL,
    at         TEXT NOT NULL,
    op_id      TEXT NOT NULL DEFAULT '',
    state      TEXT NOT NULL
);

CREATE TABLE quota_snapshots (
    account_id  TEXT NOT NULL,
    at          TEXT NOT NULL,
    quota_usage INTEGER NOT NULL DEFAULT 0,
    config_json TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (account_id, at)
);

CREATE TABLE jobs (
    id           TEXT PRIMARY KEY,
    kind         TEXT NOT NULL,
    payload_json TEXT NOT NULL DEFAULT '',
    run_at       TEXT NOT NULL,
    lease_owner  TEXT NOT NULL DEFAULT '',
    lease_until  TEXT NOT NULL DEFAULT '',
    attempts     INTEGER NOT NULL DEFAULT 0,
    max_attempts INTEGER NOT NULL DEFAULT 0,
    last_error   TEXT NOT NULL DEFAULT '',
    state        TEXT NOT NULL DEFAULT 'pending'
);

CREATE TABLE audit_log (
    seq          INTEGER PRIMARY KEY AUTOINCREMENT,
    at           TEXT NOT NULL,
    principal_id TEXT NOT NULL DEFAULT '',
    actor        TEXT NOT NULL DEFAULT '',
    action       TEXT NOT NULL,
    target       TEXT NOT NULL DEFAULT '',
    op_id        TEXT NOT NULL DEFAULT '',
    detail_json  TEXT NOT NULL DEFAULT '',
    prev_hash    TEXT NOT NULL DEFAULT '',
    hash         TEXT NOT NULL
);

CREATE TABLE oauth_clients (
    client_id     TEXT PRIMARY KEY,
    kind          TEXT NOT NULL,
    metadata_json TEXT NOT NULL DEFAULT '',
    fetched_at    TEXT NOT NULL DEFAULT ''
);

CREATE TABLE oauth_codes (
    code_hash    TEXT PRIMARY KEY,
    resource     TEXT NOT NULL DEFAULT '',
    scope        TEXT NOT NULL DEFAULT '',
    expires_at   TEXT NOT NULL,
    principal_id TEXT NOT NULL DEFAULT ''
);

CREATE TABLE oauth_tokens (
    token_hash   TEXT PRIMARY KEY,
    resource     TEXT NOT NULL DEFAULT '',
    scope        TEXT NOT NULL DEFAULT '',
    expires_at   TEXT NOT NULL,
    principal_id TEXT NOT NULL DEFAULT ''
);

CREATE TABLE webhook_events (
    id           TEXT PRIMARY KEY,
    platform     TEXT NOT NULL,
    delivery_key TEXT NOT NULL UNIQUE,
    received_at  TEXT NOT NULL,
    payload_json TEXT NOT NULL DEFAULT '',
    processed_at TEXT NOT NULL DEFAULT ''
);

CREATE TABLE inbox_items (
    id         TEXT PRIMARY KEY,
    account_id TEXT NOT NULL,
    kind       TEXT NOT NULL,
    ref_id     TEXT NOT NULL DEFAULT '',
    at         TEXT NOT NULL,
    seen       INTEGER NOT NULL DEFAULT 0
);

-- +goose Down

DROP TABLE IF EXISTS inbox_items;
DROP TABLE IF EXISTS webhook_events;
DROP TABLE IF EXISTS oauth_tokens;
DROP TABLE IF EXISTS oauth_codes;
DROP TABLE IF EXISTS oauth_clients;
DROP TABLE IF EXISTS audit_log;
DROP TABLE IF EXISTS jobs;
DROP TABLE IF EXISTS quota_snapshots;
DROP TABLE IF EXISTS quota_ledger;
DROP TABLE IF EXISTS approval_links;
DROP TABLE IF EXISTS approval_codes;
DROP TABLE IF EXISTS operation_events;
DROP TABLE IF EXISTS operations;
DROP TABLE IF EXISTS staged_media;
DROP TABLE IF EXISTS tokens;
DROP TABLE IF EXISTS accounts;
DROP TABLE IF EXISTS meta_apps;
DROP TABLE IF EXISTS principals;
