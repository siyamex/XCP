-- The skeleton of new accounts' home folders (ADM-ACC-15): the admin's
-- (owner '') for every new account, a reseller's instead for its customers.
-- data is the canonical tar.gz of package skel.

CREATE TABLE skeletons (
    owner_id   TEXT PRIMARY KEY,   -- '' = the admin; else the reseller's login
    data       BLOB NOT NULL,
    files      INTEGER NOT NULL,
    bytes      INTEGER NOT NULL,
    updated_at TEXT NOT NULL
) STRICT;
