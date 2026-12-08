-- PHP extensions an account turns on or off (USR-WEB-03, ADR-0100): JSON lists of names.
CREATE TABLE account_php_ext (
    account_id TEXT PRIMARY KEY REFERENCES accounts (id) ON DELETE CASCADE,
    enable     TEXT NOT NULL DEFAULT '[]',
    disable    TEXT NOT NULL DEFAULT '[]',
    updated_at TEXT NOT NULL
) STRICT;
