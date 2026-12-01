-- PostgreSQL databases and users (ADM-DB-07, USR-DB-08, ADR-0058): the
-- engine column takes 'pgsql' too. SQLite cannot change a CHECK, so both
-- tables are made again; db_grants, which points at them, is kept aside
-- meanwhile so that dropping the old tables deletes none of its rows.

CREATE TABLE db_grants_keep AS SELECT * FROM db_grants;
DROP TABLE db_grants;

CREATE TABLE databases_new (
    id         TEXT PRIMARY KEY,
    account_id TEXT NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    engine     TEXT NOT NULL DEFAULT 'mysql' CHECK (engine IN ('mysql', 'pgsql')),
    name       TEXT NOT NULL,
    created_at TEXT NOT NULL
) STRICT;
INSERT INTO databases_new SELECT id, account_id, engine, name, created_at FROM databases;
DROP TABLE databases;
ALTER TABLE databases_new RENAME TO databases;
CREATE UNIQUE INDEX databases_engine_name ON databases (engine, name);
CREATE INDEX databases_account ON databases (account_id);

CREATE TABLE db_users_new (
    id           TEXT PRIMARY KEY,
    account_id   TEXT NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    engine       TEXT NOT NULL DEFAULT 'mysql' CHECK (engine IN ('mysql', 'pgsql')),
    name         TEXT NOT NULL,
    password_enc BLOB NOT NULL,  -- the server's own hash or verifier, encrypted
    created_at   TEXT NOT NULL,
    updated_at   TEXT NOT NULL
) STRICT;
INSERT INTO db_users_new SELECT id, account_id, engine, name, password_enc, created_at, updated_at FROM db_users;
DROP TABLE db_users;
ALTER TABLE db_users_new RENAME TO db_users;
CREATE UNIQUE INDEX db_users_engine_name ON db_users (engine, name);
CREATE INDEX db_users_account ON db_users (account_id);

CREATE TABLE db_grants (
    db_user_id  TEXT NOT NULL REFERENCES db_users (id) ON DELETE CASCADE,
    database_id TEXT NOT NULL REFERENCES databases (id) ON DELETE CASCADE,
    privileges  TEXT NOT NULL,  -- JSON array: ["ALL"] or names like "SELECT"
    PRIMARY KEY (db_user_id, database_id)
) STRICT;
INSERT INTO db_grants SELECT db_user_id, database_id, privileges FROM db_grants_keep;
DROP TABLE db_grants_keep;
CREATE INDEX db_grants_database ON db_grants (database_id);
