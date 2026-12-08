-- Backup destinations and schedules of resellers and customers (RSL-BAK-01,
-- USR-BAK-04, ADR-0093). owner_id is '' for the server's own (the admin's),
-- a reseller's login ID, or 'a:<account id>' for a customer's own. A backup
-- made by an owner's schedule says whose it was, so each schedule prunes only
-- its own backups.
ALTER TABLE backup_destinations ADD COLUMN owner_id TEXT NOT NULL DEFAULT '';
ALTER TABLE backups ADD COLUMN owner_run TEXT NOT NULL DEFAULT '';
CREATE TABLE backup_owner_schedules (
    owner_id TEXT PRIMARY KEY,
    schedule TEXT NOT NULL,
    last_run TEXT NOT NULL DEFAULT ''
) STRICT;
