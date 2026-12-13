-- DNS cluster (ADM-DNS-06, ADR-0108): secondary DNS servers that pull this server's zones.
CREATE TABLE dns_secondaries (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL UNIQUE,
    address    TEXT NOT NULL UNIQUE,
    ns_name    TEXT NOT NULL DEFAULT '',
    enabled    INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL
) STRICT;
