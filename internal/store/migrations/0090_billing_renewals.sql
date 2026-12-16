-- Storefront, stage 2 (ADR-0128): packages that renew, and the subscription an account gets from a paid order.
ALTER TABLE store_prices ADD COLUMN cycle TEXT NOT NULL DEFAULT 'once' CHECK (cycle IN ('once', 'monthly', 'yearly'));
ALTER TABLE orders ADD COLUMN kind TEXT NOT NULL DEFAULT 'new' CHECK (kind IN ('new', 'renewal'));
ALTER TABLE orders ADD COLUMN cycle TEXT NOT NULL DEFAULT 'once';
CREATE TABLE subscriptions (
    account_id   TEXT PRIMARY KEY,           -- no foreign key: a terminated account's row is removed by the daily job
    username     TEXT NOT NULL,
    email        TEXT NOT NULL,              -- lower case; asked for again when renewing
    package_name TEXT NOT NULL,
    amount_minor INTEGER NOT NULL,           -- what it renews at, fixed when bought
    currency     TEXT NOT NULL,
    cycle        TEXT NOT NULL CHECK (cycle IN ('monthly', 'yearly')),
    paid_until   TEXT NOT NULL,
    state        TEXT NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'suspended'))  -- suspended: by the daily job, for non-payment
) STRICT;
CREATE INDEX subscriptions_due ON subscriptions(state, paid_until);
