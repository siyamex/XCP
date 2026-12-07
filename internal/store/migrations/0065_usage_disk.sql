-- The disk an account's home used at the end of each day (RSL-USE-02,
-- ADR-0079): one row per account and day, the last measure of that day.
-- Removed with the account; kept for 400 days.
CREATE TABLE usage_disk (
    account_id TEXT NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    day        TEXT NOT NULL,   -- 2006-01-02, UTC
    bytes      INTEGER NOT NULL,
    PRIMARY KEY (account_id, day)
) STRICT, WITHOUT ROWID;
