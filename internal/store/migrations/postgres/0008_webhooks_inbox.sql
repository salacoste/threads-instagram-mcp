-- +goose Up

ALTER TABLE inbox_items ADD COLUMN text_json TEXT NOT NULL DEFAULT '';
ALTER TABLE inbox_items ADD COLUMN processed_at TEXT NOT NULL DEFAULT '';

CREATE UNIQUE INDEX IF NOT EXISTS idx_inbox_items_account_kind_ref
    ON inbox_items(account_id, kind, ref_id);

CREATE INDEX IF NOT EXISTS idx_inbox_items_account_at_id
    ON inbox_items(account_id, at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_inbox_items_at
    ON inbox_items(at);

CREATE INDEX IF NOT EXISTS idx_webhook_events_received_at
    ON webhook_events(received_at);

-- +goose Down

DROP INDEX IF EXISTS idx_webhook_events_received_at;
DROP INDEX IF EXISTS idx_inbox_items_at;
DROP INDEX IF EXISTS idx_inbox_items_account_at_id;
DROP INDEX IF EXISTS idx_inbox_items_account_kind_ref;
ALTER TABLE inbox_items DROP COLUMN IF EXISTS processed_at;
ALTER TABLE inbox_items DROP COLUMN IF EXISTS text_json;
