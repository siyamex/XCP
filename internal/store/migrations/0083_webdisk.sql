-- Web Disk (USR-FILE-07, ADR-0110): WebDAV logins that reach a folder of an account's home.
CREATE TABLE webdisk_users (
    id            TEXT PRIMARY KEY,
    account_id    TEXT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    name          TEXT NOT NULL,
    folder        TEXT NOT NULL DEFAULT '',
    password_hash TEXT NOT NULL,
    read_only     INTEGER NOT NULL DEFAULT 0,
    enabled       INTEGER NOT NULL DEFAULT 1,
    created_at    TEXT NOT NULL,
    last_used_at  TEXT,
    UNIQUE (account_id, name)
) STRICT;
