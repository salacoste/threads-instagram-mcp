-- +goose Up

CREATE TABLE drafts (
    id                 TEXT PRIMARY KEY,
    principal_id       TEXT NOT NULL,
    platform           TEXT NOT NULL,
    account            TEXT NOT NULL DEFAULT '',
    status             TEXT NOT NULL,
    title              TEXT NOT NULL DEFAULT '',
    payload_json       TEXT NOT NULL,
    tags_json          TEXT NOT NULL DEFAULT '[]',
    notes              TEXT NOT NULL DEFAULT '',
    target_schedule_at TEXT NOT NULL DEFAULT '',
    promoted_op_id     TEXT NOT NULL DEFAULT '',
    created_at         TEXT NOT NULL,
    updated_at         TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_drafts_principal_status_updated
    ON drafts(principal_id, status, updated_at DESC);

-- +goose Down

DROP INDEX IF EXISTS idx_drafts_principal_status_updated;
DROP TABLE IF EXISTS drafts;
