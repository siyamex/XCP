-- Domain transfers (ADR-0211): an order can move a registered domain here. The holder's auth (EPP) code is kept sealed until it is
-- sent to the registrar, then forgotten.
ALTER TABLE orders ADD COLUMN transfer INTEGER NOT NULL DEFAULT 0;
ALTER TABLE orders ADD COLUMN transfer_code BLOB;
