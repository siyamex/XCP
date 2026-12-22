-- Billing, step 3 (ADR-0172): coupons, add-ons sold on top of a package, and the extra limits they give an account.
CREATE TABLE coupons (
    code       TEXT PRIMARY KEY,                    -- upper case
    kind       TEXT NOT NULL CHECK (kind IN ('percent', 'fixed')),
    value      INTEGER NOT NULL CHECK (value > 0),  -- basis points for percent (1000 = 10%), minor units for fixed
    currency   TEXT NOT NULL DEFAULT '',            -- fixed only
    recurring  INTEGER NOT NULL DEFAULT 0,          -- also takes off every renewal
    packages   TEXT NOT NULL DEFAULT '',            -- JSON list of package ids; empty for all
    cycles     TEXT NOT NULL DEFAULT '',            -- JSON list of cycles; empty for all
    expires_at TEXT,
    max_uses   INTEGER NOT NULL DEFAULT 0,          -- 0: no limit
    uses       INTEGER NOT NULL DEFAULT 0,          -- paid orders that used it
    created_at TEXT NOT NULL
) STRICT;

CREATE TABLE store_addons (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    price_minor INTEGER NOT NULL CHECK (price_minor >= 0),
    currency    TEXT NOT NULL,
    cycle       TEXT NOT NULL CHECK (cycle IN ('monthly', 'quarterly', 'semiannually', 'yearly', 'biennially', 'triennially')),
    limits      TEXT NOT NULL,                      -- JSON: what it adds, {"disk_mb": 10240, "mailboxes": 10}
    for_sale    INTEGER NOT NULL DEFAULT 1,
    created_at  TEXT NOT NULL
) STRICT;

-- The add-ons an account has. While a row is active its limits are added to the package's (plans.EntitlementsOf).
CREATE TABLE account_addons (
    id           TEXT PRIMARY KEY,
    account_id   TEXT NOT NULL,
    addon_id     TEXT NOT NULL,
    name         TEXT NOT NULL,
    limits       TEXT NOT NULL,                     -- copied when bought: changing the add-on later does not change it
    amount_minor INTEGER NOT NULL,                  -- the list price of one period
    currency     TEXT NOT NULL,
    cycle        TEXT NOT NULL,
    paid_until   TEXT NOT NULL,
    state        TEXT NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'cancelled', 'lapsed')),
    cancelled    INTEGER NOT NULL DEFAULT 0,        -- the customer stopped it: it ends with the paid time
    created_at   TEXT NOT NULL
) STRICT;
CREATE INDEX account_addons_account ON account_addons(account_id, state);
