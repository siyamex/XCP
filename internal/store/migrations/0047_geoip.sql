-- Country networks for the firewall's country blocking (ADM-SEC-02):
-- fetched per country and family by the panel, refreshed weekly.

CREATE TABLE geoip_zones (
    country    TEXT NOT NULL,     -- ISO 3166-1 alpha-2, lower case
    family     INTEGER NOT NULL CHECK (family IN (4, 6)),
    cidrs      TEXT NOT NULL,     -- one network per line
    count      INTEGER NOT NULL,
    fetched_at TEXT NOT NULL,
    PRIMARY KEY (country, family)
) STRICT;
