-- Reseller IP delegation (ADM-RSL-04, RSL-IP-01): an address of the pool
-- delegated to a reseller can be dedicated to that reseller's customers
-- only, by the reseller or an admin.

ALTER TABLE server_ips ADD COLUMN reseller_id TEXT REFERENCES logins (id) ON DELETE SET NULL;
