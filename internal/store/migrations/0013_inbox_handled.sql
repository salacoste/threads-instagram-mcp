-- +goose Up

CREATE TABLE inbox_handled (
    principal_id TEXT NOT NULL,
    item_id      TEXT NOT NULL,
    handled      INTEGER NOT NULL DEFAULT 1,
    updated_at   TEXT NOT NULL,
    PRIMARY KEY (principal_id, item_id)
);

CREATE INDEX IF NOT EXISTS idx_inbox_handled_principal
    ON inbox_handled(principal_id, handled);

-- +goose Down

DROP INDEX IF EXISTS idx_inbox_handled_principal;
DROP TABLE IF EXISTS inbox_handled;
