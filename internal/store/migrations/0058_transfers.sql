-- Transfers from other servers over SSH (ADM-MIG-04, ADR-0063).

CREATE TABLE transfer_sources (
    id           TEXT PRIMARY KEY,
    name         TEXT NOT NULL UNIQUE,
    host         TEXT NOT NULL,
    port         INTEGER NOT NULL CHECK (port BETWEEN 1 AND 65535),
    username     TEXT NOT NULL,
    public_key   TEXT NOT NULL,             -- for the source's authorized_keys
    key_enc      BLOB NOT NULL,             -- the private key, encrypted
    password_enc BLOB,                      -- when the source takes a password instead
    host_key     TEXT NOT NULL DEFAULT '',  -- pinned at the first test, authorized_keys format
    created_at   TEXT NOT NULL
) STRICT;

CREATE TABLE transfers (
    id          TEXT PRIMARY KEY,
    source_id   TEXT REFERENCES transfer_sources (id) ON DELETE SET NULL,
    source_name TEXT NOT NULL,
    remote_user TEXT NOT NULL,
    username    TEXT NOT NULL,
    import_id   TEXT NOT NULL DEFAULT '',
    status      TEXT NOT NULL CHECK (status IN ('running', 'ok', 'failed')),
    log         TEXT NOT NULL DEFAULT '[]',
    created_by  TEXT NOT NULL,
    created_at  TEXT NOT NULL,
    updated_at  TEXT NOT NULL
) STRICT;
