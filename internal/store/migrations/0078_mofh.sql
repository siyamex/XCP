-- Accounts made at a MyOwnFreeHost reseller through its API (ADR-0104). The API
-- cannot list them, so the panel keeps its own record. No password is kept.
CREATE TABLE mofh_accounts (
    id          TEXT PRIMARY KEY,
    username    TEXT NOT NULL UNIQUE,
    vp_username TEXT NOT NULL DEFAULT '',
    domain      TEXT NOT NULL,
    plan        TEXT NOT NULL,
    email       TEXT NOT NULL,
    status      TEXT NOT NULL DEFAULT 'active',
    created_by  TEXT NOT NULL,
    created_at  TEXT NOT NULL
) STRICT;
