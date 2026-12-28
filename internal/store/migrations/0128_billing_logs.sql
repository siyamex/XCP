-- The store's email kinds, a customer's choice of emails, and a log of what passed between the store and its payment gateways
-- (ADR-0214).
ALTER TABLE billing_emails ADD COLUMN kind TEXT NOT NULL DEFAULT '';

-- The optional kinds a customer switched off, by the address the store writes to.
CREATE TABLE billing_mail_prefs (
    email      TEXT PRIMARY KEY,
    off        TEXT NOT NULL DEFAULT '[]',
    updated_at TEXT NOT NULL
) STRICT;

-- Requests to gateways and bridges (out) and their callbacks and webhooks (in). event_id makes a failure notice once per event.
CREATE TABLE gateway_log (
    id         TEXT PRIMARY KEY,
    seller_id  TEXT NOT NULL DEFAULT '',
    gateway    TEXT NOT NULL,
    direction  TEXT NOT NULL CHECK (direction IN ('in', 'out')),
    action     TEXT NOT NULL,
    order_id   TEXT NOT NULL DEFAULT '',
    ok         INTEGER NOT NULL,
    detail     TEXT NOT NULL DEFAULT '',
    event_id   TEXT,
    created_at TEXT NOT NULL
) STRICT;
CREATE UNIQUE INDEX gateway_log_event ON gateway_log(event_id) WHERE event_id IS NOT NULL;
CREATE INDEX gateway_log_seller ON gateway_log(seller_id, created_at);
