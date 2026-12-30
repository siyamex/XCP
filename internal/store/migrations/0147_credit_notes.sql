-- Every refund of an invoice is a credit note with a number of its own series, per seller (ADR-0249); so are those made before.
ALTER TABLE payments ADD COLUMN credit_no INTEGER;
DROP TRIGGER payments_no_update; -- payments are append-only (0124); only the new column is filled here
UPDATE payments SET credit_no = n.no FROM (
    SELECT id, ROW_NUMBER() OVER (PARTITION BY seller_id ORDER BY created_at, rowid) AS no FROM payments WHERE kind = 'refund'
) AS n WHERE payments.id = n.id;
CREATE TRIGGER payments_no_update BEFORE UPDATE ON payments
BEGIN
    SELECT RAISE(ABORT, 'payments are append-only');
END;
CREATE UNIQUE INDEX payments_credit_no ON payments (seller_id, credit_no) WHERE credit_no IS NOT NULL;
