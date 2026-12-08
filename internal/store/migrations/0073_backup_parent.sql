-- Incremental backups (ADM-BAK-03, ADR-0098): the backup an incremental one adds to.
ALTER TABLE backups ADD COLUMN parent_id TEXT NOT NULL DEFAULT '';
