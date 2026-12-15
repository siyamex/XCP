-- External MariaDB servers (ADM-DB-06, ADR-0118) and the server an account's databases live on ('' is this server's own).
CREATE TABLE db_servers (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL UNIQUE,
    host        TEXT NOT NULL,
    port        INTEGER NOT NULL,
    admin_user  TEXT NOT NULL,
    password    TEXT NOT NULL,                -- sealed with the master key
    ca          TEXT NOT NULL DEFAULT '',
    client_host TEXT NOT NULL,
    is_default  INTEGER NOT NULL DEFAULT 0,   -- new accounts get this server
    created_at  TEXT NOT NULL
) STRICT;
CREATE UNIQUE INDEX db_servers_default ON db_servers (is_default) WHERE is_default = 1;
ALTER TABLE accounts ADD COLUMN db_server_id TEXT NOT NULL DEFAULT '';
