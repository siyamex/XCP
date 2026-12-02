-- The Redis of an account (USR-DB-09, ADR-0065).

CREATE TABLE account_redis (
    account_id TEXT PRIMARY KEY REFERENCES accounts (id) ON DELETE CASCADE,
    enabled    INTEGER NOT NULL DEFAULT 0,
    memory_mb  INTEGER NOT NULL DEFAULT 64 CHECK (memory_mb BETWEEN 8 AND 8192)
) STRICT;
