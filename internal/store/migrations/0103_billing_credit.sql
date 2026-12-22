-- Billing, step 2 (ADR-0171): the credit of an account, as a ledger. The balance is the sum of its rows, per currency.
CREATE TABLE credit_ledger (
    id           TEXT PRIMARY KEY,
    account_id   TEXT NOT NULL,
    amount_minor INTEGER NOT NULL,     -- positive adds credit, negative uses it
    currency     TEXT NOT NULL,
    reason       TEXT NOT NULL,
    order_id     TEXT NOT NULL DEFAULT '',
    actor        TEXT NOT NULL,         -- the login that added it, or "system"
    created_at   TEXT NOT NULL
) STRICT;
CREATE INDEX credit_ledger_account ON credit_ledger(account_id, currency);
