-- +goose Up

CREATE TABLE dm_flows (
    id              TEXT PRIMARY KEY,
    principal_id    TEXT NOT NULL,
    account_id      TEXT NOT NULL,
    name            TEXT NOT NULL,
    trigger_kind    TEXT NOT NULL,
    trigger_config  TEXT NOT NULL DEFAULT '{}',
    entry_node_id   TEXT NOT NULL,
    current_version INTEGER NOT NULL DEFAULT 1,
    enabled         INTEGER NOT NULL DEFAULT 0,
    hourly_cap      INTEGER NOT NULL DEFAULT 200 CHECK (hourly_cap >= 1 AND hourly_cap <= 700),
    pending_op_id   TEXT NOT NULL DEFAULT '',
    stats_started   INTEGER NOT NULL DEFAULT 0,
    stats_completed INTEGER NOT NULL DEFAULT 0,
    created_at      TEXT NOT NULL,
    updated_at      TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_dm_flows_lookup
    ON dm_flows(principal_id, account_id, enabled);

CREATE INDEX IF NOT EXISTS idx_dm_flows_pending_op
    ON dm_flows(pending_op_id);

CREATE TABLE dm_flow_versions (
    flow_id       TEXT NOT NULL REFERENCES dm_flows(id) ON DELETE CASCADE,
    version       INTEGER NOT NULL,
    principal_id  TEXT NOT NULL,
    entry_node_id TEXT NOT NULL,
    dag_json      TEXT NOT NULL,
    created_at    TEXT NOT NULL,
    PRIMARY KEY (flow_id, version)
);

CREATE INDEX IF NOT EXISTS idx_dm_flow_versions_principal
    ON dm_flow_versions(principal_id, flow_id);

CREATE TABLE crm_contacts (
    id               TEXT PRIMARY KEY,
    principal_id     TEXT NOT NULL,
    account_id       TEXT NOT NULL,
    igsid            TEXT NOT NULL,
    username         TEXT NOT NULL DEFAULT '',
    email_ct         BYTEA,
    email_hmac       TEXT NOT NULL DEFAULT '',
    custom_fields_ct BYTEA,
    kek_id           TEXT NOT NULL DEFAULT '',
    consent_at       TEXT NOT NULL DEFAULT '',
    consent_source   TEXT NOT NULL DEFAULT '',
    consent_flow_id  TEXT NOT NULL DEFAULT '',
    created_at       TEXT NOT NULL,
    updated_at       TEXT NOT NULL,
    UNIQUE(principal_id, account_id, igsid)
);

CREATE INDEX IF NOT EXISTS idx_crm_contacts_principal_account
    ON crm_contacts(principal_id, account_id, created_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_crm_contacts_email_hmac
    ON crm_contacts(principal_id, account_id, email_hmac);

CREATE TABLE crm_contact_tags (
    contact_id   TEXT NOT NULL REFERENCES crm_contacts(id) ON DELETE CASCADE,
    principal_id TEXT NOT NULL,
    tag          TEXT NOT NULL,
    created_at   TEXT NOT NULL,
    PRIMARY KEY (contact_id, tag)
);

CREATE INDEX IF NOT EXISTS idx_crm_contact_tags_lookup
    ON crm_contact_tags(principal_id, tag, contact_id);

CREATE TABLE dm_private_reply_claims (
    account_id       TEXT NOT NULL,
    comment_id       TEXT NOT NULL,
    principal_id     TEXT NOT NULL,
    webhook_event_id TEXT NOT NULL,
    owner_kind       TEXT NOT NULL,
    owner_id         TEXT NOT NULL,
    claimed_at       TEXT NOT NULL,
    PRIMARY KEY (account_id, comment_id),
    UNIQUE(webhook_event_id)
);

CREATE INDEX IF NOT EXISTS idx_dm_private_reply_claims_principal
    ON dm_private_reply_claims(principal_id, claimed_at DESC);

CREATE TABLE dm_sessions (
    id                TEXT PRIMARY KEY,
    principal_id      TEXT NOT NULL,
    account_id        TEXT NOT NULL,
    flow_id           TEXT NOT NULL,
    flow_version      INTEGER NOT NULL,
    contact_id        TEXT NOT NULL,
    igsid             TEXT NOT NULL,
    status            TEXT NOT NULL,
    current_node_id   TEXT NOT NULL DEFAULT '',
    retry_count       INTEGER NOT NULL DEFAULT 0,
    version           INTEGER NOT NULL DEFAULT 1,
    last_inbound_at   TEXT NOT NULL DEFAULT '',
    window_expires_at TEXT NOT NULL DEFAULT '',
    vars_ct           BYTEA,
    kek_id            TEXT NOT NULL DEFAULT '',
    handoff_until     TEXT NOT NULL DEFAULT '',
    created_at        TEXT NOT NULL,
    updated_at        TEXT NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_dm_sessions_one_active
    ON dm_sessions(account_id, contact_id)
    WHERE status IN ('awaiting_first_reply', 'active', 'delayed');

CREATE INDEX IF NOT EXISTS idx_dm_sessions_principal_flow
    ON dm_sessions(principal_id, flow_id, status, updated_at DESC);

CREATE INDEX IF NOT EXISTS idx_dm_sessions_contact
    ON dm_sessions(principal_id, contact_id, updated_at DESC);

CREATE TABLE dm_account_pacing (
    account_id   TEXT PRIMARY KEY,
    principal_id TEXT NOT NULL,
    hour_bucket  TEXT NOT NULL,
    hour_count   INTEGER NOT NULL DEFAULT 0,
    last_sent_at TEXT NOT NULL DEFAULT ''
);

CREATE TABLE crm_webhook_outbox (
    id               TEXT PRIMARY KEY,
    principal_id     TEXT NOT NULL,
    account_id       TEXT NOT NULL,
    contact_id       TEXT NOT NULL DEFAULT '',
    flow_id          TEXT NOT NULL DEFAULT '',
    session_id       TEXT NOT NULL DEFAULT '',
    idempotency_key  TEXT NOT NULL,
    url              TEXT NOT NULL,
    preset           TEXT NOT NULL DEFAULT 'generic',
    secret_vault_key TEXT NOT NULL DEFAULT '',
    payload_ct       BYTEA,
    kek_id           TEXT NOT NULL DEFAULT '',
    status           TEXT NOT NULL DEFAULT 'pending',
    attempts         INTEGER NOT NULL DEFAULT 0,
    max_attempts     INTEGER NOT NULL DEFAULT 8,
    next_attempt_at  TEXT NOT NULL,
    lease_owner      TEXT NOT NULL DEFAULT '',
    lease_until      TEXT NOT NULL DEFAULT '',
    last_error       TEXT NOT NULL DEFAULT '',
    delivered_at     TEXT NOT NULL DEFAULT '',
    created_at       TEXT NOT NULL,
    updated_at       TEXT NOT NULL,
    UNIQUE(idempotency_key)
);

CREATE INDEX IF NOT EXISTS idx_crm_webhook_outbox_due
    ON crm_webhook_outbox(status, next_attempt_at, id);

CREATE INDEX IF NOT EXISTS idx_crm_webhook_outbox_principal_status
    ON crm_webhook_outbox(principal_id, status, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_crm_webhook_outbox_contact
    ON crm_webhook_outbox(principal_id, contact_id, status);

-- +goose Down

DROP INDEX IF EXISTS idx_crm_webhook_outbox_contact;
DROP INDEX IF EXISTS idx_crm_webhook_outbox_principal_status;
DROP INDEX IF EXISTS idx_crm_webhook_outbox_due;
DROP TABLE IF EXISTS crm_webhook_outbox;
DROP TABLE IF EXISTS dm_account_pacing;
DROP INDEX IF EXISTS idx_dm_sessions_contact;
DROP INDEX IF EXISTS idx_dm_sessions_principal_flow;
DROP INDEX IF EXISTS idx_dm_sessions_one_active;
DROP TABLE IF EXISTS dm_sessions;
DROP INDEX IF EXISTS idx_dm_private_reply_claims_principal;
DROP TABLE IF EXISTS dm_private_reply_claims;
DROP INDEX IF EXISTS idx_crm_contact_tags_lookup;
DROP TABLE IF EXISTS crm_contact_tags;
DROP INDEX IF EXISTS idx_crm_contacts_email_hmac;
DROP INDEX IF EXISTS idx_crm_contacts_principal_account;
DROP TABLE IF EXISTS crm_contacts;
DROP INDEX IF EXISTS idx_dm_flow_versions_principal;
DROP TABLE IF EXISTS dm_flow_versions;
DROP INDEX IF EXISTS idx_dm_flows_pending_op;
DROP INDEX IF EXISTS idx_dm_flows_lookup;
DROP TABLE IF EXISTS dm_flows;
