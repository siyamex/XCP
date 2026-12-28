-- B8 (ADR-0204): the store's emails to customers (invoices, reminders, suspensions), each sent by a job that retries, and kept as
-- the record of what was sent and when.
CREATE TABLE billing_emails (
    id         TEXT PRIMARY KEY,
    seller_id  TEXT NOT NULL DEFAULT '',
    to_addr    TEXT NOT NULL,
    subject    TEXT NOT NULL,
    body       TEXT NOT NULL,
    status     TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'sent', 'failed')),
    attempts   INTEGER NOT NULL DEFAULT 0,
    error      TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    sent_at    TEXT
) STRICT;
CREATE INDEX billing_emails_to ON billing_emails(to_addr, created_at);
CREATE INDEX billing_emails_seller ON billing_emails(seller_id, created_at);
