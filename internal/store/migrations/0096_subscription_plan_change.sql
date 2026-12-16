-- Storefront (ADR-0140): which package a subscription is on, and the one the customer chose to move to at the next renewal ('' for none).
ALTER TABLE subscriptions ADD COLUMN package_id TEXT NOT NULL DEFAULT '';
ALTER TABLE subscriptions ADD COLUMN next_package_id TEXT NOT NULL DEFAULT '';
