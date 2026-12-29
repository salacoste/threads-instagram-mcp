-- +goose Up

CREATE TABLE ig_hashtag_budget (
    principal_id       TEXT NOT NULL,
    account_id         TEXT NOT NULL,
    normalized_hashtag TEXT NOT NULL,
    hashtag_id         TEXT NOT NULL,
    first_seen_at      TEXT NOT NULL,
    PRIMARY KEY (principal_id, account_id, normalized_hashtag)
);

CREATE INDEX IF NOT EXISTS idx_ig_hashtag_budget_window
    ON ig_hashtag_budget(principal_id, account_id, first_seen_at);

-- +goose Down

DROP INDEX IF EXISTS idx_ig_hashtag_budget_window;
DROP TABLE IF EXISTS ig_hashtag_budget;
