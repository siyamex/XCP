-- Regional and compound taxes (ADR-0212): an invoice can carry a second tax (Canada's PST or QST, a US state's county tax), charged on
-- the net or, compound, on the net plus the first tax. tax_minor stays the whole tax; tax2_minor is the second tax's part of it.
ALTER TABLE orders ADD COLUMN tax2_name TEXT NOT NULL DEFAULT '';
ALTER TABLE orders ADD COLUMN tax2_bp INTEGER NOT NULL DEFAULT 0;
ALTER TABLE orders ADD COLUMN tax2_minor INTEGER NOT NULL DEFAULT 0;

-- Frozen on a numbered invoice, like the rest of its amounts (ADR-0209).
CREATE TRIGGER orders_numbered_frozen_tax2 BEFORE UPDATE OF tax2_name, tax2_bp, tax2_minor ON orders
WHEN OLD.invoice_no IS NOT NULL AND (NEW.tax2_name IS NOT OLD.tax2_name OR NEW.tax2_bp IS NOT OLD.tax2_bp OR NEW.tax2_minor IS NOT OLD.tax2_minor)
BEGIN
    SELECT RAISE(ABORT, 'numbered invoice is immutable');
END;
