-- +goose Up

UPDATE accounts
SET auth_profile = 'threads'
WHERE auth_profile NOT IN ('threads', 'ig_login', 'fb_login_page', 'unified');

ALTER TABLE accounts ALTER COLUMN auth_profile SET DEFAULT 'threads';
ALTER TABLE accounts ADD CONSTRAINT chk_accounts_auth_profile
    CHECK (auth_profile IN ('threads', 'ig_login', 'fb_login_page', 'unified'));

-- +goose Down

ALTER TABLE accounts DROP CONSTRAINT IF EXISTS chk_accounts_auth_profile;
ALTER TABLE accounts ALTER COLUMN auth_profile SET DEFAULT '';
