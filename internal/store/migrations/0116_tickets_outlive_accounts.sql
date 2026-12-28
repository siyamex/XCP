-- Tickets outlive their account (B1, ADR-0203): removing an account keeps its support history, which disputes and chargebacks
-- are argued with. The ticket keeps the opener's name and loses the account's id.
-- SQLite runs foreign key actions on DROP TABLE too, so ticket_messages is copied and dropped first: dropping tickets while the
-- messages still point at it would delete every message.
CREATE TABLE tickets_new (
    id              TEXT PRIMARY KEY,
    subject         TEXT NOT NULL,
    status          TEXT NOT NULL DEFAULT 'open',
    opener_id       TEXT NOT NULL,
    opener_role     TEXT NOT NULL,
    opener_name     TEXT NOT NULL,
    account_id      TEXT REFERENCES accounts(id) ON DELETE SET NULL,
    handler_id      TEXT NOT NULL DEFAULT '',
    escalated       INTEGER NOT NULL DEFAULT 0,
    created_at      TEXT NOT NULL,
    updated_at      TEXT NOT NULL,
    closed_at       TEXT
) STRICT;
-- Rows left behind by deletes made with foreign keys off (the sqlite3 shell's default) must not stop the upgrade: an account that is gone
-- becomes NULL, and a message whose ticket is gone, which no page can show, is not copied.
INSERT INTO tickets_new SELECT id, subject, status, opener_id, opener_role, opener_name,
    CASE WHEN account_id IN (SELECT id FROM accounts) THEN account_id END, handler_id, escalated, created_at, updated_at, closed_at FROM tickets;

CREATE TABLE ticket_messages_new (
    id           TEXT PRIMARY KEY,
    ticket_id    TEXT NOT NULL REFERENCES tickets_new(id) ON DELETE CASCADE,
    author_id    TEXT NOT NULL,
    author_role  TEXT NOT NULL,
    author_name  TEXT NOT NULL,
    body         TEXT NOT NULL,
    note         INTEGER NOT NULL DEFAULT 0,
    created_at   TEXT NOT NULL
) STRICT;
INSERT INTO ticket_messages_new SELECT id, ticket_id, author_id, author_role, author_name, body, note, created_at FROM ticket_messages
    WHERE ticket_id IN (SELECT id FROM tickets) ORDER BY rowid;

DROP TABLE ticket_messages;
DROP TABLE tickets;
ALTER TABLE tickets_new RENAME TO tickets;
ALTER TABLE ticket_messages_new RENAME TO ticket_messages;
CREATE INDEX tickets_handler ON tickets(handler_id, status, updated_at);
CREATE INDEX tickets_opener ON tickets(opener_id, updated_at);
CREATE INDEX tickets_account ON tickets(account_id, updated_at);
CREATE INDEX ticket_messages_ticket ON ticket_messages(ticket_id, created_at);
