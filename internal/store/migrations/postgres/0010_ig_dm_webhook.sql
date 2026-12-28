-- +goose Up

ALTER TABLE webhook_events ADD COLUMN ignored_reason TEXT NOT NULL DEFAULT '';

-- +goose Down

ALTER TABLE webhook_events DROP COLUMN IF EXISTS ignored_reason;
