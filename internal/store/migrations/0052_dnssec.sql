-- DNSSEC per zone (ADM-DNS-05, USR-DNS-05): signed by PowerDNS when on.

ALTER TABLE dns_zones ADD COLUMN dnssec INTEGER NOT NULL DEFAULT 0;
