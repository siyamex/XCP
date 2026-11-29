-- More backup destinations (ADM-BAK-02, ADR-0052): FTP/FTPS, Google Drive
-- and Dropbox through rclone. SQLite cannot change a CHECK, so the table is
-- made again; backup_remote, which points at it, is kept aside meanwhile so
-- dropping the old table deletes none of its rows.

CREATE TABLE backup_remote_keep AS SELECT * FROM backup_remote;
DROP TABLE backup_remote;

CREATE TABLE backup_destinations_new (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL UNIQUE,
    kind        TEXT NOT NULL CHECK (kind IN ('folder', 'sftp', 's3', 'ftp', 'gdrive', 'dropbox')),
    config      TEXT NOT NULL,
    secrets_enc BLOB,
    created_at  TEXT NOT NULL,
    updated_at  TEXT NOT NULL
) STRICT;
INSERT INTO backup_destinations_new SELECT id, name, kind, config, secrets_enc, created_at, updated_at FROM backup_destinations;
DROP TABLE backup_destinations;
ALTER TABLE backup_destinations_new RENAME TO backup_destinations;

CREATE TABLE backup_remote (
    backup_id      TEXT NOT NULL REFERENCES backups (id) ON DELETE CASCADE,
    destination_id TEXT NOT NULL REFERENCES backup_destinations (id) ON DELETE CASCADE,
    status         TEXT NOT NULL CHECK (status IN ('running', 'ok', 'failed')),
    detail         TEXT NOT NULL DEFAULT '',
    size           INTEGER NOT NULL DEFAULT 0,
    at             TEXT NOT NULL,
    PRIMARY KEY (backup_id, destination_id)
) STRICT;
INSERT INTO backup_remote SELECT backup_id, destination_id, status, detail, size, at FROM backup_remote_keep;
DROP TABLE backup_remote_keep;
