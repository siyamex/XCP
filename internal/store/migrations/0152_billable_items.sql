-- Things to bill with an account's next invoice (ADR-0255): work done, extras, and traffic over the package's limit.
CREATE TABLE billable_items (
    id           TEXT PRIMARY KEY,
    seller_id    TEXT NOT NULL,
    account_id   TEXT NOT NULL,             -- kept when the account goes: it was billed
    description  TEXT NOT NULL,
    amount_minor INTEGER NOT NULL CHECK (amount_minor > 0),
    currency     TEXT NOT NULL,
    period       TEXT NOT NULL DEFAULT '',  -- the month of a traffic charge (2026-12); empty for one added by hand
    order_id     TEXT NOT NULL DEFAULT '',  -- the invoice it went on; empty: waiting
    created_at   TEXT NOT NULL
) STRICT;
CREATE UNIQUE INDEX billable_items_period ON billable_items (account_id, period) WHERE period <> '';
CREATE INDEX billable_items_open ON billable_items (account_id, order_id);
-- What each started GB of traffic over the monthly limit costs, and since when: only whole months after that are charged.
ALTER TABLE store_prices ADD COLUMN over_minor INTEGER NOT NULL DEFAULT 0 CHECK (over_minor >= 0);
ALTER TABLE store_prices ADD COLUMN over_since TEXT NOT NULL DEFAULT '';
