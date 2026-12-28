-- Domains as their registrar has them (ADR-0223): checked daily; the transfer lock and privacy as last set or seen.
ALTER TABLE domain_registrations ADD COLUMN reg_status TEXT NOT NULL DEFAULT '';
ALTER TABLE domain_registrations ADD COLUMN locked INTEGER NOT NULL DEFAULT 0;
ALTER TABLE domain_registrations ADD COLUMN privacy INTEGER NOT NULL DEFAULT 0;
ALTER TABLE domain_registrations ADD COLUMN synced_at TEXT;
ALTER TABLE domain_registrations ADD COLUMN sync_error TEXT NOT NULL DEFAULT '';
