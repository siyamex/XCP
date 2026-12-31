-- ADR-0263: a zone may name ns1 and ns2 of its own domain, whatever the server's name servers are.
ALTER TABLE dns_zones ADD COLUMN own_ns INTEGER NOT NULL DEFAULT 0 CHECK (own_ns IN (0, 1));
-- The next dns.sync applies every zone again: they get the addresses of the name servers inside them.
UPDATE dns_zones SET serving = 0;
