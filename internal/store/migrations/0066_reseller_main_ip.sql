-- A reseller's own shared address (RSL-IP-02, ADR-0080): one of the addresses
-- delegated to them, used for the websites of all their customers that have
-- no dedicated address of that family. At most one per reseller and family.
ALTER TABLE server_ips ADD COLUMN main_for TEXT REFERENCES logins (id) ON DELETE SET NULL;
CREATE UNIQUE INDEX server_ips_main ON server_ips (main_for, family) WHERE main_for IS NOT NULL;
