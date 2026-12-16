-- Storefront (ADR-0144): when Stripe told us a customer disputed the payment of an order.
ALTER TABLE orders ADD COLUMN disputed_at TEXT;
