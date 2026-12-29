-- +goose Up

ALTER TABLE oauth_tokens ADD COLUMN rotated_at TEXT NOT NULL DEFAULT '';
ALTER TABLE oauth_tokens ADD COLUMN revoked_reason TEXT NOT NULL DEFAULT '';

CREATE INDEX idx_oauth_tokens_family_rotated ON oauth_tokens(family_id, rotated_at);

-- +goose Down

DROP INDEX IF EXISTS idx_oauth_tokens_family_rotated;

ALTER TABLE oauth_tokens DROP COLUMN revoked_reason;
ALTER TABLE oauth_tokens DROP COLUMN rotated_at;
