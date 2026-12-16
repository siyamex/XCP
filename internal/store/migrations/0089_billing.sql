-- The storefront (billing, stage 1, ADR-0127): which packages are for sale and at what price, the orders, and the Stripe events already handled.
-- Money is whole minor units (cents) with a currency code.
CREATE TABLE store_prices (
    package_id  TEXT PRIMARY KEY REFERENCES packages(id) ON DELETE CASCADE,
    price_minor INTEGER NOT NULL CHECK (price_minor >= 0),
    currency    TEXT NOT NULL,
    for_sale    INTEGER NOT NULL DEFAULT 0,
    blurb       TEXT NOT NULL DEFAULT ''
) STRICT;
CREATE TABLE orders (
    id              TEXT PRIMARY KEY,
    package_id      TEXT NOT NULL,
    package_name    TEXT NOT NULL,
    email           TEXT NOT NULL,
    username        TEXT NOT NULL,
    domain          TEXT NOT NULL,
    password_sealed BLOB,                       -- the customer's chosen password until the account exists, then NULL
    amount_minor    INTEGER NOT NULL,
    currency        TEXT NOT NULL,
    status          TEXT NOT NULL,              -- awaiting_payment, paid, active, needs_attention
    detail          TEXT NOT NULL DEFAULT '',
    stripe_session  TEXT NOT NULL DEFAULT '',
    account_id      TEXT NOT NULL DEFAULT '',
    created_at      TEXT NOT NULL,
    paid_at         TEXT
) STRICT;
CREATE UNIQUE INDEX orders_stripe_session ON orders(stripe_session) WHERE stripe_session <> '';
CREATE INDEX orders_status ON orders(status, created_at);
CREATE TABLE stripe_events (
    id         TEXT PRIMARY KEY,
    created_at TEXT NOT NULL
) STRICT;
