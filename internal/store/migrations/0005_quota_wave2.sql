-- +goose Up

ALTER TABLE quota_snapshots ADD COLUMN bucket TEXT NOT NULL DEFAULT 'posts';
ALTER TABLE quota_snapshots ADD COLUMN exhausted_until TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_quota_snapshots_acct_bucket_at
    ON quota_snapshots(account_id, bucket, at);

CREATE TABLE breaker_resets (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    account_id TEXT NOT NULL,
    at         TEXT NOT NULL,
    actor      TEXT NOT NULL,
    reason     TEXT NOT NULL DEFAULT ''
);

CREATE INDEX idx_breaker_resets_acct_at
    ON breaker_resets(account_id, at);

CREATE INDEX IF NOT EXISTS idx_audit_log_principal_seq
    ON audit_log(principal_id, seq);

-- +goose Down

DROP INDEX IF EXISTS idx_audit_log_principal_seq;
DROP INDEX IF EXISTS idx_breaker_resets_acct_at;
DROP TABLE IF EXISTS breaker_resets;
DROP INDEX IF EXISTS idx_quota_snapshots_acct_bucket_at;
ALTER TABLE quota_snapshots DROP COLUMN exhausted_until;
ALTER TABLE quota_snapshots DROP COLUMN bucket;
