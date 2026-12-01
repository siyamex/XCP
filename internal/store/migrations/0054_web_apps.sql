-- Node.js and Python apps (USR-APP-03, 04; ADR-0059): one per domain, run
-- by a systemd unit as the account on a loopback port the domain proxies to.

CREATE TABLE web_apps (
    id         TEXT PRIMARY KEY,
    account_id TEXT NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    domain_id  TEXT NOT NULL UNIQUE REFERENCES domains (id) ON DELETE CASCADE,
    kind       TEXT NOT NULL CHECK (kind IN ('node', 'python')),
    mode       TEXT NOT NULL DEFAULT '' CHECK (mode IN ('', 'wsgi', 'asgi')),
    root       TEXT NOT NULL,             -- folder below the home
    entry      TEXT NOT NULL,             -- node: .js file; python: module:callable
    port       INTEGER NOT NULL UNIQUE CHECK (port BETWEEN 20000 AND 29999),
    env_enc    BLOB NOT NULL,             -- JSON object of environment variables, encrypted
    enabled    INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
) STRICT;

CREATE INDEX web_apps_account ON web_apps (account_id);
