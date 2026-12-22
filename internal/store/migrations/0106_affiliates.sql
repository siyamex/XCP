-- Affiliates (ADR-0178): customers who joined and their codes, the accounts each referred, and what each paid order earned them.
CREATE TABLE affiliates (
    account_id TEXT PRIMARY KEY,
    code       TEXT NOT NULL UNIQUE,              -- in the link: /store?ref=<code>
    created_at TEXT NOT NULL
) STRICT;
CREATE TABLE affiliate_referrals (
    account_id   TEXT PRIMARY KEY,                -- the account that ordered through the link
    affiliate_id TEXT NOT NULL,
    created_at   TEXT NOT NULL
) STRICT;
CREATE INDEX affiliate_referrals_by ON affiliate_referrals(affiliate_id);
CREATE TABLE affiliate_commissions (
    id           TEXT PRIMARY KEY,
    affiliate_id TEXT NOT NULL,
    order_id     TEXT NOT NULL UNIQUE,
    amount_minor INTEGER NOT NULL CHECK (amount_minor > 0),
    currency     TEXT NOT NULL,
    status       TEXT NOT NULL CHECK (status IN ('pending', 'paid')),
    created_at   TEXT NOT NULL,
    paid_at      TEXT
) STRICT;
CREATE INDEX affiliate_commissions_by ON affiliate_commissions(affiliate_id, status);
ALTER TABLE orders ADD COLUMN affiliate TEXT NOT NULL DEFAULT '';  -- the affiliate whose link the order came through
