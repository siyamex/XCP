-- Dynamic DNS hosts (USR-DNS-06, ADR-0070): a name in one of an account's
-- zones whose A and AAAA records a secret token updates. Only a hash of the
-- token is kept.

CREATE TABLE ddns_hosts (
    id             TEXT PRIMARY KEY,
    account_id     TEXT NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    zone_id        TEXT NOT NULL REFERENCES dns_zones (id) ON DELETE CASCADE,
    name           TEXT NOT NULL,                 -- fully qualified, like the records'
    token_hash     TEXT NOT NULL UNIQUE,          -- SHA-256 of the token, hex
    ttl            INTEGER NOT NULL DEFAULT 120 CHECK (ttl BETWEEN 60 AND 3600),
    enabled        INTEGER NOT NULL DEFAULT 1,
    ip4            TEXT NOT NULL DEFAULT '',      -- what the records say now
    ip6            TEXT NOT NULL DEFAULT '',
    last_update_at TEXT,                          -- the last change of an address
    last_source    TEXT NOT NULL DEFAULT '',      -- the address the last change came from
    created_at     TEXT NOT NULL,
    UNIQUE (zone_id, name)
) STRICT;

CREATE INDEX ddns_hosts_account ON ddns_hosts (account_id);
