-- Plugins (ADM-DEV-03, ADR-0115): the installed ones; their files are in <state>/plugins/<id>/.
CREATE TABLE plugins (
    id           TEXT PRIMARY KEY,
    name         TEXT NOT NULL,
    version      TEXT NOT NULL,
    description  TEXT NOT NULL DEFAULT '',
    author       TEXT NOT NULL DEFAULT '',
    manifest     TEXT NOT NULL,             -- plugin.json as checked
    sha256       TEXT NOT NULL,             -- of the archive
    enabled      INTEGER NOT NULL DEFAULT 0,
    installed_at TEXT NOT NULL,
    updated_at   TEXT NOT NULL
);
