-- Leech protection (USR-WEB-11, ADR-0196): the addresses each user of a
-- protected folder signed in from lately, as xcp-logd reads them from the
-- access logs. Rows older than the window are deleted.

CREATE TABLE leech_logins (
    domain_id TEXT NOT NULL REFERENCES domains (id) ON DELETE CASCADE,
    folder    TEXT NOT NULL,
    user      TEXT NOT NULL,
    ip        TEXT NOT NULL,
    last_at   TEXT NOT NULL,
    PRIMARY KEY (domain_id, folder, user, ip)
) STRICT;

CREATE INDEX leech_logins_last ON leech_logins (last_at);
