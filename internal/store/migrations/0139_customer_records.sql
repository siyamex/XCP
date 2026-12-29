-- Customer records (ADR-0231): groups with a discount, own fields, saved addresses, and the billing cycle chosen for the next renewal.
CREATE TABLE customer_groups (
    id          TEXT PRIMARY KEY,
    seller_id   TEXT NOT NULL DEFAULT '',
    name        TEXT NOT NULL,
    discount_bp INTEGER NOT NULL DEFAULT 0 CHECK (discount_bp BETWEEN 0 AND 10000),
    created_at  TEXT NOT NULL
) STRICT;
CREATE TABLE customer_meta (
    account_id TEXT PRIMARY KEY,
    group_id   TEXT NOT NULL DEFAULT '',
    fields     TEXT NOT NULL DEFAULT '{}',  -- JSON: the store's own fields, by id
    addresses  TEXT NOT NULL DEFAULT '[]',  -- JSON: up to 5 saved addresses
    updated_at TEXT NOT NULL
) STRICT;
CREATE TRIGGER customer_meta_account_gone AFTER DELETE ON accounts BEGIN
    DELETE FROM customer_meta WHERE account_id = OLD.id;
END;
ALTER TABLE subscriptions ADD COLUMN next_cycle TEXT NOT NULL DEFAULT '';
