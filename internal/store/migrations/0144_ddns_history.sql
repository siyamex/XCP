-- ADR-0239: the address changes of a dynamic DNS host, newest 50 kept.
CREATE TABLE ddns_updates (
    id      INTEGER PRIMARY KEY,
    host_id TEXT NOT NULL REFERENCES ddns_hosts (id) ON DELETE CASCADE,
    at      TEXT NOT NULL,
    source  TEXT NOT NULL DEFAULT '',   -- the address the change came from
    ip4     TEXT NOT NULL DEFAULT '',
    ip6     TEXT NOT NULL DEFAULT ''
) STRICT;

CREATE INDEX ddns_updates_host ON ddns_updates (host_id, id);
