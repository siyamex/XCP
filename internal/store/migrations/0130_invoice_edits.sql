-- Invoices (ADR-0216): money paid in parts before the invoice is settled, and the late fee added once.
ALTER TABLE orders ADD COLUMN part_minor INTEGER NOT NULL DEFAULT 0 CHECK (part_minor >= 0);
ALTER TABLE orders ADD COLUMN late_fee INTEGER NOT NULL DEFAULT 0;
