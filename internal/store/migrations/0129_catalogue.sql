-- The catalogue and the checkout (ADR-0215): categories, setup fees, products sold only by link, trials, stock, one per customer,
-- questions asked at order, add-ons chosen at order, approval by a person, a fraud review, and the terms accepted.
ALTER TABLE store_prices ADD COLUMN category TEXT NOT NULL DEFAULT '';
ALTER TABLE store_prices ADD COLUMN setup_minor INTEGER NOT NULL DEFAULT 0 CHECK (setup_minor >= 0);
ALTER TABLE store_prices ADD COLUMN hidden INTEGER NOT NULL DEFAULT 0;           -- on sale, not listed: ordered by its link
ALTER TABLE store_prices ADD COLUMN trial_days INTEGER NOT NULL DEFAULT 0;
ALTER TABLE store_prices ADD COLUMN stock INTEGER NOT NULL DEFAULT -1;           -- -1: no limit
ALTER TABLE store_prices ADD COLUMN once_per_customer INTEGER NOT NULL DEFAULT 0;
ALTER TABLE store_prices ADD COLUMN approval INTEGER NOT NULL DEFAULT 0;         -- a person approves each paid order
ALTER TABLE store_prices ADD COLUMN fields TEXT NOT NULL DEFAULT '[]';           -- JSON: questions asked at order

ALTER TABLE orders ADD COLUMN recurring_minor INTEGER;                 -- what each renewal lists: the package without setup fee and add-ons; NULL: price_minor
ALTER TABLE orders ADD COLUMN trial_days INTEGER NOT NULL DEFAULT 0;
ALTER TABLE orders ADD COLUMN addons TEXT NOT NULL DEFAULT '';          -- JSON: add-on ids chosen at order
ALTER TABLE orders ADD COLUMN answers TEXT NOT NULL DEFAULT '';         -- JSON: answers to the package's questions
ALTER TABLE orders ADD COLUMN review TEXT NOT NULL DEFAULT '';          -- why a person must approve it; '' for none
ALTER TABLE orders ADD COLUMN approved INTEGER NOT NULL DEFAULT 0;
ALTER TABLE orders ADD COLUMN ip TEXT NOT NULL DEFAULT '';
ALTER TABLE orders ADD COLUMN terms_at TEXT;                            -- when the buyer accepted the store's terms
ALTER TABLE orders ADD COLUMN terms_url TEXT NOT NULL DEFAULT '';
CREATE INDEX orders_ip ON orders(ip, created_at);
