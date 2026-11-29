-- System backups (ADM-BAK-05): the panel's database and the server's
-- configuration, packed by the agent under the reserved name "xcp".

CREATE TABLE system_backups (
    id            TEXT PRIMARY KEY,
    kind          TEXT NOT NULL CHECK (kind IN ('manual', 'scheduled')),
    status        TEXT NOT NULL CHECK (status IN ('running', 'ok', 'failed')),
    file          TEXT NOT NULL DEFAULT '',
    size          INTEGER NOT NULL DEFAULT 0,
    sha256        TEXT NOT NULL DEFAULT '',
    files         INTEGER NOT NULL DEFAULT 0,
    detail        TEXT NOT NULL DEFAULT '',
    job_id        TEXT NOT NULL DEFAULT '',
    remote_status TEXT NOT NULL DEFAULT '',  -- '', running, ok or failed: the copy to the schedule's destination
    remote_detail TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL,
    finished_at   TEXT
) STRICT;

CREATE INDEX system_backups_created ON system_backups (created_at);
