-- Saved cards and automatic collection (ADR-0222). A customer's card, saved by Stripe Checkout for payments made without
-- them, is kept per hosting account; only Stripe's ids and what the customer is shown (brand, last digits, expiry) are kept here.
CREATE TABLE saved_cards (
    account_id TEXT PRIMARY KEY,
    seller_id  TEXT NOT NULL,             -- the store whose Stripe account holds the card
    customer   TEXT NOT NULL,             -- Stripe customer (cus_)
    method     TEXT NOT NULL,             -- Stripe payment method (pm_)
    brand      TEXT NOT NULL DEFAULT '',
    last4      TEXT NOT NULL DEFAULT '',
    exp        TEXT NOT NULL DEFAULT '',  -- MM/YYYY
    created_at TEXT NOT NULL
) STRICT;

-- card: the card a paid checkout saved, as JSON, until the order has its account; charge_tries and charge_next: the
-- automatic attempts on an account's invoice so far, and when the next may be made.
-- A removed account's card goes with it.
CREATE TRIGGER saved_cards_account_gone AFTER DELETE ON accounts BEGIN
    DELETE FROM saved_cards WHERE account_id = OLD.id;
END;

ALTER TABLE orders ADD COLUMN card TEXT NOT NULL DEFAULT '';
ALTER TABLE orders ADD COLUMN charge_tries INTEGER NOT NULL DEFAULT 0;
ALTER TABLE orders ADD COLUMN charge_next TEXT;
