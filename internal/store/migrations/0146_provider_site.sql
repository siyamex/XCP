-- ADR-0247: a hosting provider's own home page. The admins' (owner '') and one per reseller. draft is what the editor shows;
-- published is what visitors see ('' until it is published once).
CREATE TABLE provider_sites (
    owner_id     TEXT PRIMARY KEY,
    enabled      INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1)),
    draft        TEXT NOT NULL DEFAULT '',
    published    TEXT NOT NULL DEFAULT '',
    domain_id    TEXT REFERENCES domains (id) ON DELETE SET NULL,  -- a website on this server that shows it
    updated_at   TEXT NOT NULL,
    published_at TEXT
) STRICT;
CREATE UNIQUE INDEX provider_sites_domain ON provider_sites (domain_id) WHERE domain_id IS NOT NULL;

CREATE TABLE provider_site_images (
    id         TEXT PRIMARY KEY,
    owner_id   TEXT NOT NULL,
    name       TEXT NOT NULL,
    type       TEXT NOT NULL,
    data       BLOB NOT NULL,
    created_at TEXT NOT NULL
) STRICT;
CREATE INDEX provider_site_images_owner ON provider_site_images (owner_id, created_at);

-- Themes the admin uploaded, each as its zip.
CREATE TABLE provider_themes (
    id         TEXT PRIMARY KEY,
    version    TEXT NOT NULL,
    data       BLOB NOT NULL,
    created_at TEXT NOT NULL
) STRICT;

-- The public status page: what is wrong or planned, and what was said about it.
CREATE TABLE incidents (
    id         TEXT PRIMARY KEY,
    owner_id   TEXT NOT NULL,
    title      TEXT NOT NULL,
    kind       TEXT NOT NULL CHECK (kind IN ('incident', 'maintenance')),
    impact     TEXT NOT NULL CHECK (impact IN ('minor', 'major', 'critical')),
    status     TEXT NOT NULL CHECK (status IN ('scheduled', 'investigating', 'identified', 'monitoring', 'resolved')),
    affects    TEXT NOT NULL DEFAULT '',
    starts_at  TEXT NOT NULL,
    ended_at   TEXT,
    created_at TEXT NOT NULL
) STRICT;
CREATE INDEX incidents_owner ON incidents (owner_id, starts_at);
CREATE TABLE incident_updates (
    id          TEXT PRIMARY KEY,
    incident_id TEXT NOT NULL REFERENCES incidents (id) ON DELETE CASCADE,
    status      TEXT NOT NULL,
    body        TEXT NOT NULL,
    created_at  TEXT NOT NULL
) STRICT;
CREATE INDEX incident_updates_incident ON incident_updates (incident_id, created_at);
