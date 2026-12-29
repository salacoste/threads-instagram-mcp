-- +goose Up

CREATE TABLE studio_review_links (
    id                    TEXT PRIMARY KEY,
    principal_id          TEXT NOT NULL,
    token_hash            TEXT NOT NULL UNIQUE,
    op_ids_json           TEXT NOT NULL,
    label                 TEXT NOT NULL DEFAULT '',
    allow_approve         INTEGER NOT NULL DEFAULT 1,
    allow_request_changes INTEGER NOT NULL DEFAULT 1,
    expires_at            TEXT NOT NULL,
    revoked_at            TEXT NOT NULL DEFAULT '',
    created_at            TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_studio_review_links_principal_created
    ON studio_review_links(principal_id, created_at DESC);

-- +goose Down

DROP INDEX IF EXISTS idx_studio_review_links_principal_created;
DROP TABLE IF EXISTS studio_review_links;
