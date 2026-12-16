-- Storefront (ADR-0131): a running number for each paid order, shown on its receipt.
ALTER TABLE orders ADD COLUMN invoice_no INTEGER;
CREATE UNIQUE INDEX orders_invoice_no ON orders(invoice_no) WHERE invoice_no IS NOT NULL;
