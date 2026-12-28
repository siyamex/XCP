-- Customer privacy (ADR-0217): a numbered invoice keeps what it says was charged, but once its customer is gone and the
-- retention time has passed, the buyer's name and address may be taken off it, once (anonymised 0 -> 1). Nothing else changes.
ALTER TABLE orders ADD COLUMN anonymised INTEGER NOT NULL DEFAULT 0;

DROP TRIGGER orders_numbered_frozen;
CREATE TRIGGER orders_numbered_frozen BEFORE UPDATE ON orders
WHEN OLD.invoice_no IS NOT NULL AND (
    NEW.invoice_no IS NOT OLD.invoice_no OR
    NEW.amount_minor IS NOT OLD.amount_minor OR
    NEW.currency IS NOT OLD.currency OR
    NEW.price_minor IS NOT OLD.price_minor OR
    NEW.discount_minor IS NOT OLD.discount_minor OR
    NEW.net_minor IS NOT OLD.net_minor OR
    NEW.tax_minor IS NOT OLD.tax_minor OR
    NEW.tax_name IS NOT OLD.tax_name OR
    NEW.tax_bp IS NOT OLD.tax_bp OR
    NEW.reverse_charge IS NOT OLD.reverse_charge OR
    NEW.credit_minor IS NOT OLD.credit_minor OR
    NEW.paid_at IS NOT OLD.paid_at OR
    NEW.lines IS NOT OLD.lines OR
    (NEW.buyer IS NOT OLD.buyer AND NOT (OLD.anonymised = 0 AND NEW.anonymised = 1)) OR
    NEW.anonymised < OLD.anonymised OR
    NEW.seller_id IS NOT OLD.seller_id OR
    (OLD.seller <> '' AND NEW.seller IS NOT OLD.seller)
)
BEGIN
    SELECT RAISE(ABORT, 'numbered invoice is immutable');
END;
