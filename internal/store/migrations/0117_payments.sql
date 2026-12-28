-- Payments and refunds, a row each (B6, ADR-0203): how and when money came in or went back, with its reference. An invoice can
-- now be refunded in parts; orders.refunded_minor is how much of it went back so far, and refunded_at is set once all of it has.
CREATE TABLE payments (
    id           TEXT PRIMARY KEY,
    order_id     TEXT NOT NULL,                  -- no foreign key: invoices are never deleted, and neither is their history
    seller_id    TEXT NOT NULL DEFAULT '',
    kind         TEXT NOT NULL CHECK (kind IN ('payment', 'refund')),
    method       TEXT NOT NULL,                  -- stripe, paypal, bank, cash, cheque, card, other, credit
    amount_minor INTEGER NOT NULL CHECK (amount_minor > 0),
    currency     TEXT NOT NULL,
    reference    TEXT NOT NULL DEFAULT '',       -- Stripe's payment, PayPal's capture, the bank's reference
    note         TEXT NOT NULL DEFAULT '',
    created_by   TEXT NOT NULL DEFAULT '',       -- the login that recorded it; empty: Stripe, PayPal or the store itself
    created_at   TEXT NOT NULL
) STRICT;
CREATE INDEX payments_order ON payments(order_id, created_at);
CREATE INDEX payments_seller ON payments(seller_id, kind, created_at);

ALTER TABLE orders ADD COLUMN refunded_minor INTEGER NOT NULL DEFAULT 0;
UPDATE orders SET refunded_minor = amount_minor WHERE refunded_at IS NOT NULL;

-- The history so far, from the invoices: what came from outside the store (the part not paid from credit), and each full refund.
INSERT INTO payments (id, order_id, seller_id, kind, method, amount_minor, currency, reference, created_at)
    SELECT 'pay-' || id, id, seller_id, 'payment', CASE WHEN method = '' THEN 'other' ELSE method END, amount_minor - credit_minor, currency, payment_intent, paid_at
    FROM orders WHERE invoice_no IS NOT NULL AND paid_at IS NOT NULL AND amount_minor - credit_minor > 0;
-- A full refund sent what came from outside back there (or all to credit when there was nothing to send it back to) and the credit part to credit.
INSERT INTO payments (id, order_id, seller_id, kind, method, amount_minor, currency, reference, created_at)
    SELECT 'ref-' || id, id, seller_id, 'refund', CASE WHEN payment_intent = '' THEN 'credit' WHEN payment_intent LIKE 'paypal:%' THEN 'paypal' ELSE 'stripe' END,
        CASE WHEN payment_intent = '' THEN amount_minor ELSE amount_minor - credit_minor END, currency, payment_intent, refunded_at
    FROM orders WHERE refunded_at IS NOT NULL AND amount_minor > 0 AND (payment_intent = '' OR amount_minor - credit_minor > 0);
INSERT INTO payments (id, order_id, seller_id, kind, method, amount_minor, currency, created_at)
    SELECT 'rfc-' || id, id, seller_id, 'refund', 'credit', credit_minor, currency, refunded_at
    FROM orders WHERE refunded_at IS NOT NULL AND payment_intent <> '' AND credit_minor > 0;
