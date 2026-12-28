-- +goose Up

ALTER TABLE jobs ADD COLUMN dedupe_key TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_jobs_state_run_at
    ON jobs(state, run_at);

CREATE INDEX IF NOT EXISTS idx_jobs_lease_until
    ON jobs(lease_until);

CREATE UNIQUE INDEX IF NOT EXISTS idx_jobs_dedupe_key
    ON jobs(dedupe_key)
    WHERE dedupe_key != '';

-- +goose Down

DROP INDEX IF EXISTS idx_jobs_dedupe_key;
DROP INDEX IF EXISTS idx_jobs_lease_until;
DROP INDEX IF EXISTS idx_jobs_state_run_at;
ALTER TABLE jobs DROP COLUMN IF EXISTS dedupe_key;
