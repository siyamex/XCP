-- Storefront (ADR-0134): the Stripe payment of an order, and when it was refunded.
ALTER TABLE orders ADD COLUMN payment_intent TEXT NOT NULL DEFAULT '';
ALTER TABLE orders ADD COLUMN refunded_at TEXT;
