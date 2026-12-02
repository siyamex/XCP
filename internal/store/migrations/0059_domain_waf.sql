-- The web application firewall per domain (ADM-SEC-04, USR-WEB-10, ADR-0064).

CREATE TABLE domain_waf (
    domain_id TEXT PRIMARY KEY REFERENCES domains (id) ON DELETE CASCADE,
    mode      TEXT NOT NULL DEFAULT '' CHECK (mode IN ('', 'on', 'detect', 'off')), -- '': the server's default
    disabled  TEXT NOT NULL DEFAULT '[]'                                          -- JSON array of CRS rule IDs
) STRICT;
