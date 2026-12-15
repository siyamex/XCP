-- Nodes (multi-node, stage 1, ADR-0119): other servers whose agents this panel calls, and the node an account lives on ('' is this server).
CREATE TABLE nodes (
    id           TEXT PRIMARY KEY,
    name         TEXT NOT NULL UNIQUE,
    address      TEXT NOT NULL,              -- host:port of the node's agent
    public_ip    TEXT NOT NULL DEFAULT '',   -- what DNS records of its accounts point to
    status       TEXT NOT NULL DEFAULT 'pending',  -- pending, online, offline, refused
    detail       TEXT NOT NULL DEFAULT '',
    version      TEXT NOT NULL DEFAULT '',
    hostname     TEXT NOT NULL DEFAULT '',
    created_at   TEXT NOT NULL,
    last_seen_at TEXT
) STRICT;
-- The panel's own certificate authority for nodes, and the certificate the panel dials them with. Keys are sealed.
CREATE TABLE node_pki (
    id          INTEGER PRIMARY KEY CHECK (id = 1),
    ca_cert     TEXT NOT NULL,
    ca_key      TEXT NOT NULL,
    client_cert TEXT NOT NULL,
    client_key  TEXT NOT NULL,
    created_at  TEXT NOT NULL
) STRICT;
ALTER TABLE accounts ADD COLUMN node_id TEXT NOT NULL DEFAULT '';
