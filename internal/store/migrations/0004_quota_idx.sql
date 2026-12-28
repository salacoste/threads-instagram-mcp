-- +goose Up

CREATE INDEX IF NOT EXISTS idx_quota_ledger_account_bucket_at
    ON quota_ledger(account_id, bucket, at);

CREATE INDEX IF NOT EXISTS idx_quota_ledger_op_id
    ON quota_ledger(op_id);

-- +goose Down

DROP INDEX IF EXISTS idx_quota_ledger_op_id;
DROP INDEX IF EXISTS idx_quota_ledger_account_bucket_at;
