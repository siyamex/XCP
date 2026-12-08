-- A reseller's own panel host name (RSL-UI-01, ADR-0097): customers sign in at
-- panel.theirbrand.com, which shows the reseller's branding and has a
-- certificate of its own (issued through ACME like the server's host name).
ALTER TABLE branding ADD COLUMN panel_host TEXT NOT NULL DEFAULT '';
ALTER TABLE branding ADD COLUMN panel_host_status TEXT NOT NULL DEFAULT '';
ALTER TABLE branding ADD COLUMN panel_host_detail TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX branding_panel_host ON branding (panel_host) WHERE panel_host <> '';

CREATE TABLE panel_host_certs (
    owner_id   TEXT PRIMARY KEY,
    hostname   TEXT NOT NULL UNIQUE,
    cert_pem   TEXT NOT NULL,
    key_enc    BLOB NOT NULL,
    not_after  TEXT NOT NULL,
    created_at TEXT NOT NULL
) STRICT;
