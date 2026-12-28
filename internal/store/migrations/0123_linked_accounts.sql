-- One customer, several hosting accounts (D1, ADR-0207): a customer's login may reach other accounts they own, linked with that
-- account's own password, and each session remembers which of them it is working on.
CREATE TABLE login_accounts (
    login_id   TEXT NOT NULL REFERENCES logins(id) ON DELETE CASCADE,
    account_id TEXT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    created_at TEXT NOT NULL,
    PRIMARY KEY (login_id, account_id)
) STRICT;
CREATE INDEX login_accounts_account ON login_accounts(account_id);
ALTER TABLE sessions ADD COLUMN account_id TEXT NOT NULL DEFAULT '';  -- '' is the login's own account
-- A store order placed while signed in as a customer: the account it makes is linked to that login.
ALTER TABLE orders ADD COLUMN link_login TEXT NOT NULL DEFAULT '';
