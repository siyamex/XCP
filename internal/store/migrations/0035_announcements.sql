-- Announcements on dashboards (ADM-UI-03, ADR-0045): the admin's (owner
-- '') to customers, resellers or both, a reseller's to its own customers.
-- Each login can dismiss one.

CREATE TABLE announcements (
    id         TEXT PRIMARY KEY,
    owner_id   TEXT NOT NULL,  -- '' = the admin; else the reseller's login
    audience   TEXT NOT NULL CHECK (audience IN ('customers', 'resellers', 'all')),
    level      TEXT NOT NULL CHECK (level IN ('info', 'warning')),
    title      TEXT NOT NULL,
    body       TEXT NOT NULL,
    starts_at  TEXT NOT NULL,
    ends_at    TEXT,           -- NULL: until removed
    created_by TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
) STRICT;

CREATE INDEX announcements_owner ON announcements (owner_id, starts_at);

CREATE TABLE announcement_dismissals (
    announcement_id TEXT NOT NULL REFERENCES announcements (id) ON DELETE CASCADE,
    login_id        TEXT NOT NULL REFERENCES logins (id) ON DELETE CASCADE,
    at              TEXT NOT NULL,
    PRIMARY KEY (announcement_id, login_id)
) STRICT;
