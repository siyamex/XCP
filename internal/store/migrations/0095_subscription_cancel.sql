-- Storefront (ADR-0139): a customer who cancelled keeps the service until the paid time ends, then the account is suspended with no grace days.
ALTER TABLE subscriptions ADD COLUMN cancelled INTEGER NOT NULL DEFAULT 0;
