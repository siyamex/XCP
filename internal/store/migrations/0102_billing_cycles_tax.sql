-- Billing, step 1 (ADR-0170): a price per billing cycle, the customer's billing details, and the parts of each order's amount (price, discount,
-- net, tax, credit) fixed when the order is made.

-- Every cycle a package is sold on, with its own price. store_prices keeps the currency, the blurb, whether it is for sale, and the default cycle.
CREATE TABLE store_cycles (
    package_id  TEXT NOT NULL REFERENCES packages(id) ON DELETE CASCADE,
    cycle       TEXT NOT NULL CHECK (cycle IN ('once', 'monthly', 'quarterly', 'semiannually', 'yearly', 'biennially', 'triennially')),
    price_minor INTEGER NOT NULL CHECK (price_minor >= 0),
    PRIMARY KEY (package_id, cycle)
) STRICT;
INSERT INTO store_cycles (package_id, cycle, price_minor) SELECT package_id, cycle, price_minor FROM store_prices;

CREATE TABLE store_prices_new (
    package_id  TEXT PRIMARY KEY REFERENCES packages(id) ON DELETE CASCADE,
    price_minor INTEGER NOT NULL CHECK (price_minor >= 0),
    currency    TEXT NOT NULL,
    for_sale    INTEGER NOT NULL DEFAULT 0,
    blurb       TEXT NOT NULL DEFAULT '',
    cycle       TEXT NOT NULL DEFAULT 'once' CHECK (cycle IN ('once', 'monthly', 'quarterly', 'semiannually', 'yearly', 'biennially', 'triennially'))
) STRICT;
INSERT INTO store_prices_new SELECT package_id, price_minor, currency, for_sale, blurb, cycle FROM store_prices;
DROP TABLE store_prices;
ALTER TABLE store_prices_new RENAME TO store_prices;

CREATE TABLE subscriptions_new (
    account_id      TEXT PRIMARY KEY,
    username        TEXT NOT NULL,
    email           TEXT NOT NULL,
    package_name    TEXT NOT NULL,
    amount_minor    INTEGER NOT NULL,           -- the list price of one period, before tax and discount
    currency        TEXT NOT NULL,
    cycle           TEXT NOT NULL CHECK (cycle IN ('monthly', 'quarterly', 'semiannually', 'yearly', 'biennially', 'triennially')),
    paid_until      TEXT NOT NULL,
    state           TEXT NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'suspended')),
    reminded        TEXT NOT NULL DEFAULT '',
    cancelled       INTEGER NOT NULL DEFAULT 0,
    package_id      TEXT NOT NULL DEFAULT '',
    next_package_id TEXT NOT NULL DEFAULT '',
    coupon          TEXT NOT NULL DEFAULT ''    -- a recurring coupon that keeps applying to renewals
) STRICT;
INSERT INTO subscriptions_new (account_id, username, email, package_name, amount_minor, currency, cycle, paid_until, state, reminded, cancelled, package_id, next_package_id)
    SELECT account_id, username, email, package_name, amount_minor, currency, cycle, paid_until, state, reminded, cancelled, package_id, next_package_id FROM subscriptions;
DROP TABLE subscriptions;
ALTER TABLE subscriptions_new RENAME TO subscriptions;
CREATE INDEX subscriptions_due ON subscriptions(state, paid_until);

-- Who the customer is, for invoices and tax: one row per account, copied from the order and changed by the customer.
CREATE TABLE billing_profiles (
    account_id TEXT PRIMARY KEY,
    details    TEXT NOT NULL,                   -- JSON: name, company, address, city, region, postcode, country, tax_id, phone
    updated_at TEXT NOT NULL
) STRICT;

-- Orders get the parts of their amount and new kinds (manual invoices, upgrades, add-ons). amount_minor stays what is to be paid in all; a NULL
-- tax_minor marks an order made before this.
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
    kind            TEXT NOT NULL DEFAULT 'new' CHECK (kind IN ('new', 'renewal', 'domain', 'domain_renewal', 'manual', 'upgrade', 'addon')),
    cycle           TEXT NOT NULL DEFAULT 'once',
    invoice_no      INTEGER,
    seller          TEXT NOT NULL DEFAULT '',
    payment_intent  TEXT NOT NULL DEFAULT '',
    refunded_at     TEXT,
    disputed_at     TEXT,
    price_minor     INTEGER,                        -- the list price of what was bought
    discount_minor  INTEGER NOT NULL DEFAULT 0,
    net_minor       INTEGER,
    tax_minor       INTEGER,
    tax_name        TEXT NOT NULL DEFAULT '',
    tax_bp          INTEGER NOT NULL DEFAULT 0,
    reverse_charge  INTEGER NOT NULL DEFAULT 0,
    credit_minor    INTEGER NOT NULL DEFAULT 0,     -- paid from the account's credit; the rest by card, PayPal or bank
    buyer           TEXT NOT NULL DEFAULT '',       -- the billing details at the time, JSON
    coupon          TEXT NOT NULL DEFAULT '',
    due_at          TEXT,                           -- when an unpaid invoice must be paid
    method          TEXT NOT NULL DEFAULT '',       -- how it was paid: stripe, paypal, bank, credit, free
    lines           TEXT NOT NULL DEFAULT '',       -- JSON lines of a manual invoice, an upgrade or an add-on
    reminded        TEXT NOT NULL DEFAULT '',       -- the last reminder stage sent for an unpaid invoice
    paypal_order    TEXT NOT NULL DEFAULT ''
) STRICT;
INSERT INTO orders_new (id, package_id, package_name, email, username, domain, password_sealed, amount_minor, currency, status, detail, stripe_session, account_id, created_at, paid_at, kind, cycle, invoice_no, seller, payment_intent, refunded_at, disputed_at)
    SELECT id, package_id, package_name, email, username, domain, password_sealed, amount_minor, currency, status, detail, stripe_session, account_id, created_at, paid_at, kind, cycle, invoice_no, seller, payment_intent, refunded_at, disputed_at FROM orders;
DROP TABLE orders;
ALTER TABLE orders_new RENAME TO orders;
CREATE UNIQUE INDEX orders_stripe_session ON orders(stripe_session) WHERE stripe_session <> '';
CREATE INDEX orders_status ON orders(status, created_at);
CREATE UNIQUE INDEX orders_invoice_no ON orders(invoice_no) WHERE invoice_no IS NOT NULL;
CREATE UNIQUE INDEX orders_paypal ON orders(paypal_order) WHERE paypal_order <> '';
CREATE INDEX orders_account ON orders(account_id, created_at);
