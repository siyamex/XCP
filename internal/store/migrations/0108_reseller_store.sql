-- A reseller's own store (ADR-0182): whose sale an order is and whose customer a subscription is; '' is the admins'.
ALTER TABLE orders ADD COLUMN seller_id TEXT NOT NULL DEFAULT '';
ALTER TABLE subscriptions ADD COLUMN seller_id TEXT NOT NULL DEFAULT '';
-- Each seller numbers their own invoices from 1.
DROP INDEX orders_invoice_no;
CREATE UNIQUE INDEX orders_invoice_no ON orders(seller_id, invoice_no) WHERE invoice_no IS NOT NULL;
CREATE INDEX orders_seller ON orders(seller_id, created_at);
