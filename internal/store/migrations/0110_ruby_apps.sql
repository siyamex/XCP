-- Ruby (Rack) apps (USR-APP-05, ADR-0194): a third app kind, whose entry is
-- a .ru file. SQLite changes a CHECK only by rebuilding the table.

CREATE TABLE web_apps_new (
    id         TEXT PRIMARY KEY,
    account_id TEXT NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    domain_id  TEXT NOT NULL UNIQUE REFERENCES domains (id) ON DELETE CASCADE,
    kind       TEXT NOT NULL CHECK (kind IN ('node', 'python', 'ruby')),
    mode       TEXT NOT NULL DEFAULT '' CHECK (mode IN ('', 'wsgi', 'asgi')),
    root       TEXT NOT NULL,             -- folder below the home
    entry      TEXT NOT NULL,             -- node: .js file; python: module:callable; ruby: .ru file
    port       INTEGER NOT NULL UNIQUE CHECK (port BETWEEN 20000 AND 29999),
    env_enc    BLOB NOT NULL,             -- JSON object of environment variables, encrypted
    enabled    INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
) STRICT;

INSERT INTO web_apps_new (id, account_id, domain_id, kind, mode, root, entry, port, env_enc, enabled, created_at, updated_at)
    SELECT id, account_id, domain_id, kind, mode, root, entry, port, env_enc, enabled, created_at, updated_at FROM web_apps;

DROP TABLE web_apps;
ALTER TABLE web_apps_new RENAME TO web_apps;
CREATE INDEX web_apps_account ON web_apps (account_id);
