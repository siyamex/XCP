-- The server's extra IP addresses (ADM-IP-01..03, ADR-0043). The main
-- addresses stay in the DNS settings; these are the others, each shared
-- (account_id NULL: unused) or dedicated to one account, which has at most
-- one per family.

CREATE TABLE server_ips (
    id         TEXT PRIMARY KEY,
    address    TEXT NOT NULL UNIQUE,     -- on one of the server's interfaces
    public     TEXT NOT NULL DEFAULT '', -- behind NAT: what the world sees ('' = address)
    family     INTEGER NOT NULL CHECK (family IN (4, 6)),
    account_id TEXT REFERENCES accounts (id) ON DELETE SET NULL,
    note       TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    UNIQUE (account_id, family)
) STRICT;
