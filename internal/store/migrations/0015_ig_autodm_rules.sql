-- +goose Up

CREATE TABLE ig_autodm_rules (
    id                         TEXT PRIMARY KEY,
    principal_id               TEXT NOT NULL,
    account_id                 TEXT NOT NULL,
    media_id                   TEXT NOT NULL,
    match_mode                 TEXT NOT NULL,
    keywords_json              TEXT NOT NULL DEFAULT '[]',
    exclude_json               TEXT NOT NULL DEFAULT '[]',
    dm_templates_json          TEXT NOT NULL DEFAULT '[]',
    public_reply_templates_json TEXT NOT NULL DEFAULT '[]',
    enabled                    INTEGER NOT NULL DEFAULT 1,
    matched_count              INTEGER NOT NULL DEFAULT 0,
    sent_count                 INTEGER NOT NULL DEFAULT 0,
    last_fired_at              TEXT NOT NULL DEFAULT '',
    created_at                 TEXT NOT NULL,
    updated_at                 TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_ig_autodm_rules_lookup
    ON ig_autodm_rules(principal_id, account_id, enabled);

CREATE TABLE ig_autodm_deliveries (
    id               TEXT PRIMARY KEY,
    principal_id     TEXT NOT NULL,
    rule_id          TEXT NOT NULL,
    account_id       TEXT NOT NULL,
    media_id         TEXT NOT NULL,
    comment_id       TEXT NOT NULL,
    commenter_id     TEXT NOT NULL,
    webhook_event_id TEXT NOT NULL,
    dm_message_id    TEXT NOT NULL DEFAULT '',
    reply_comment_id TEXT NOT NULL DEFAULT '',
    status           TEXT NOT NULL,
    created_at       TEXT NOT NULL,
    UNIQUE(rule_id, comment_id),
    UNIQUE(rule_id, media_id, commenter_id),
    UNIQUE(webhook_event_id)
);

-- +goose Down

DROP TABLE IF EXISTS ig_autodm_deliveries;
DROP INDEX IF EXISTS idx_ig_autodm_rules_lookup;
DROP TABLE IF EXISTS ig_autodm_rules;
