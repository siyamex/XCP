-- Storefront (ADR-0141): domains for sale. A price per TLD, and orders of a new kind. SQLite cannot change a CHECK in place, so the orders table is rebuilt.
CREATE TABLE domain_prices (
    tld         TEXT PRIMARY KEY,                 -- the public suffix, lower case: com, co.uk
    price_minor INTEGER NOT NULL CHECK (price_minor >= 0),   -- for one year
    currency    TEXT NOT NULL,
    enabled     INTEGER NOT NULL DEFAULT 1
) STRICT;
CREATE TABLE orders_new (
    id              TEXT PRIMARY KEY,
    package_id      TEXT NOT NULL,
    package_name    TEXT NOT NULL,
    email           TEXT NOT NULL,
    username        TEXT NOT NULL,
    domain          TEXT NOT NULL,
    password_sealed BLOB,
    amount_minor    INTEGER NOT NULL,
    currency        TEXT NOT NULL,
    status          TEXT NOT NULL,
    detail          TEXT NOT NULL DEFAULT '',
    stripe_session  TEXT NOT NULL DEFAULT '',
    account_id      TEXT NOT NULL DEFAULT '',
    created_at      TEXT NOT NULL,
    paid_at         TEXT,
    kind            TEXT NOT NULL DEFAULT 'new' CHECK (kind IN ('new', 'renewal', 'domain')),
    cycle           TEXT NOT NULL DEFAULT 'once',
    invoice_no      INTEGER,
    seller          TEXT NOT NULL DEFAULT '',
    payment_intent  TEXT NOT NULL DEFAULT '',
    refunded_at     TEXT
) STRICT;
INSERT INTO orders_new (id, package_id, package_name, email, username, domain, password_sealed, amount_minor, currency, status, detail, stripe_session, account_id, created_at, paid_at, kind, cycle, invoice_no, seller, payment_intent, refunded_at)
    SELECT id, package_id, package_name, email, username, domain, password_sealed, amount_minor, currency, status, detail, stripe_session, account_id, created_at, paid_at, kind, cycle, invoice_no, seller, payment_intent, refunded_at FROM orders;
DROP TABLE orders;
ALTER TABLE orders_new RENAME TO orders;
CREATE UNIQUE INDEX orders_stripe_session ON orders(stripe_session) WHERE stripe_session <> '';
CREATE INDEX orders_status ON orders(status, created_at);
CREATE UNIQUE INDEX orders_invoice_no ON orders(invoice_no) WHERE invoice_no IS NOT NULL;
