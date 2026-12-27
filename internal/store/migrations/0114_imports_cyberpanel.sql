-- CyberPanel backups are imported too (ADM-MIG-03, ADR-0200). SQLite
-- cannot change a CHECK, so the table is made again; nothing points at it.

CREATE TABLE imports_new (
    id         TEXT PRIMARY KEY,
    source     TEXT NOT NULL CHECK (source IN ('cpanel', 'directadmin', 'hestia', 'cyberpanel')),
    file       TEXT NOT NULL,
    old_user   TEXT NOT NULL DEFAULT '',
    username   TEXT NOT NULL,
    account_id TEXT REFERENCES accounts (id) ON DELETE SET NULL,
    status     TEXT NOT NULL CHECK (status IN ('running', 'ok', 'failed')),
    log        TEXT NOT NULL DEFAULT '[]',
    warnings   TEXT NOT NULL DEFAULT '[]',
    created_by TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
) STRICT;
INSERT INTO imports_new SELECT * FROM imports;
DROP TABLE imports;
ALTER TABLE imports_new RENAME TO imports;
