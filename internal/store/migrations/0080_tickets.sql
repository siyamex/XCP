-- Tickets (ADM-SUP-01, RSL-SUP-01, USR-SUP-01, ADR-0106): a customer writes to its reseller (or the admin),
-- the reseller escalates to the admin, a reseller writes to the admin.
CREATE TABLE tickets (
    id              TEXT PRIMARY KEY,
    subject         TEXT NOT NULL,
    status          TEXT NOT NULL DEFAULT 'open',
    opener_id       TEXT NOT NULL,
    opener_role     TEXT NOT NULL,
    opener_name     TEXT NOT NULL,
    account_id      TEXT REFERENCES accounts(id) ON DELETE CASCADE,
    handler_id      TEXT NOT NULL DEFAULT '',
    escalated       INTEGER NOT NULL DEFAULT 0,
    created_at      TEXT NOT NULL,
    updated_at      TEXT NOT NULL,
    closed_at       TEXT
) STRICT;
CREATE INDEX tickets_handler ON tickets(handler_id, status, updated_at);
CREATE INDEX tickets_opener ON tickets(opener_id, updated_at);
CREATE INDEX tickets_account ON tickets(account_id, updated_at);

CREATE TABLE ticket_messages (
    id           TEXT PRIMARY KEY,
    ticket_id    TEXT NOT NULL REFERENCES tickets(id) ON DELETE CASCADE,
    author_id    TEXT NOT NULL,
    author_role  TEXT NOT NULL,
    author_name  TEXT NOT NULL,
    body         TEXT NOT NULL,
    note         INTEGER NOT NULL DEFAULT 0,
    created_at   TEXT NOT NULL
) STRICT;
CREATE INDEX ticket_messages_ticket ON ticket_messages(ticket_id, created_at);
