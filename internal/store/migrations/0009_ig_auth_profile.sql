-- +goose Up

CREATE TABLE accounts_new (
    id               TEXT PRIMARY KEY,
    principal_id     TEXT NOT NULL,
    platform         TEXT NOT NULL,
    meta_user_id     TEXT NOT NULL,
    handle           TEXT NOT NULL DEFAULT '',
    auth_profile     TEXT NOT NULL DEFAULT 'threads' CHECK(auth_profile IN ('threads', 'ig_login', 'fb_login_page', 'unified')),
    is_default       INTEGER NOT NULL DEFAULT 0,
    status           TEXT NOT NULL DEFAULT 'active',
    grant_expires_at TEXT NOT NULL DEFAULT '',
    UNIQUE(principal_id, platform, meta_user_id)
);

INSERT INTO accounts_new (id, principal_id, platform, meta_user_id, handle, auth_profile, is_default, status, grant_expires_at)
SELECT
    id,
    principal_id,
    platform,
    meta_user_id,
    handle,
    CASE
        WHEN auth_profile IN ('threads', 'ig_login', 'fb_login_page', 'unified') THEN auth_profile
        ELSE 'threads'
    END,
    is_default,
    status,
    grant_expires_at
FROM accounts;

DROP TABLE accounts;
ALTER TABLE accounts_new RENAME TO accounts;

CREATE UNIQUE INDEX idx_accounts_default
    ON accounts(principal_id, platform)
    WHERE is_default = 1 AND status != 'disconnected';

-- +goose Down

CREATE TABLE accounts_old (
    id               TEXT PRIMARY KEY,
    principal_id     TEXT NOT NULL,
    platform         TEXT NOT NULL,
    meta_user_id     TEXT NOT NULL,
    handle           TEXT NOT NULL DEFAULT '',
    auth_profile     TEXT NOT NULL DEFAULT '',
    is_default       INTEGER NOT NULL DEFAULT 0,
    status           TEXT NOT NULL DEFAULT 'active',
    grant_expires_at TEXT NOT NULL DEFAULT '',
    UNIQUE(principal_id, platform, meta_user_id)
);

INSERT INTO accounts_old (id, principal_id, platform, meta_user_id, handle, auth_profile, is_default, status, grant_expires_at)
SELECT id, principal_id, platform, meta_user_id, handle, auth_profile, is_default, status, grant_expires_at
FROM accounts;

DROP TABLE accounts;
ALTER TABLE accounts_old RENAME TO accounts;

CREATE UNIQUE INDEX idx_accounts_default
    ON accounts(principal_id, platform)
    WHERE is_default = 1 AND status != 'disconnected';
