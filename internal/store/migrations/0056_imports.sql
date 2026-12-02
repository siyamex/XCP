-- Accounts imported from other panels' backups (ADM-MIG-01, 05; ADR-0062),
-- with the steps taken and what did not come over.

CREATE TABLE imports (
    id         TEXT PRIMARY KEY,
    source     TEXT NOT NULL CHECK (source IN ('cpanel')),
    file       TEXT NOT NULL,
    old_user   TEXT NOT NULL DEFAULT '',
    username   TEXT NOT NULL,
    account_id TEXT REFERENCES accounts (id) ON DELETE SET NULL,
    status     TEXT NOT NULL CHECK (status IN ('running', 'ok', 'failed')),
    log        TEXT NOT NULL DEFAULT '[]', -- JSON array of steps
    warnings   TEXT NOT NULL DEFAULT '[]', -- JSON array
    created_by TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
) STRICT;
