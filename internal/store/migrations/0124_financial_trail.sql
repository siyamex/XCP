-- A numbered invoice is a record: once it has a number, what it says was charged, and to whom, never changes. Refunds and disputes are
-- written next to it (payments rows, refunded_minor, disputed_at), never over it. The payments record is append-only.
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
    NEW.buyer IS NOT OLD.buyer OR
    NEW.seller_id IS NOT OLD.seller_id OR
    (OLD.seller <> '' AND NEW.seller IS NOT OLD.seller)
)
BEGIN
    SELECT RAISE(ABORT, 'numbered invoice is immutable');
END;

CREATE TRIGGER orders_numbered_kept BEFORE DELETE ON orders
WHEN OLD.invoice_no IS NOT NULL
BEGIN
    SELECT RAISE(ABORT, 'numbered invoice cannot be deleted');
END;

CREATE TRIGGER payments_no_update BEFORE UPDATE ON payments
BEGIN
    SELECT RAISE(ABORT, 'payments are append-only');
END;

CREATE TRIGGER payments_no_delete BEFORE DELETE ON payments
BEGIN
    SELECT RAISE(ABORT, 'payments are append-only');
END;
