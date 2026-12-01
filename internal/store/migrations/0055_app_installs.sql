-- Apps installed from XCP's recipes (USR-APP-01, ADR-0060).

CREATE TABLE app_installs (
    id          TEXT PRIMARY KEY,
    account_id  TEXT NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    domain_id   TEXT REFERENCES domains (id) ON DELETE SET NULL,
    recipe      TEXT NOT NULL,
    version     TEXT NOT NULL DEFAULT '',
    folder      TEXT NOT NULL,             -- below the home
    url         TEXT NOT NULL,
    database_id TEXT REFERENCES databases (id) ON DELETE SET NULL,
    db_user_id  TEXT REFERENCES db_users (id) ON DELETE SET NULL,
    status      TEXT NOT NULL CHECK (status IN ('installing', 'ok', 'failed', 'removing')),
    detail      TEXT NOT NULL DEFAULT '',
    touched     INTEGER NOT NULL DEFAULT 0, -- files were unpacked into the folder: uninstalling empties it
    created_at  TEXT NOT NULL,
    updated_at  TEXT NOT NULL,
    UNIQUE (account_id, folder)
) STRICT;
