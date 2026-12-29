-- ADR-0235: a quote the admins' store sends a customer; accepted, it becomes an invoice.
CREATE TABLE quotes (
    id          TEXT PRIMARY KEY,
    account_id  TEXT NOT NULL,
    title       TEXT NOT NULL,
    lines       TEXT NOT NULL,                    -- JSON [{description, amount_minor}]
    currency    TEXT NOT NULL,
    total_minor INTEGER NOT NULL,                 -- before tax
    note        TEXT NOT NULL DEFAULT '',
    valid_until TEXT NOT NULL,
    status      TEXT NOT NULL DEFAULT 'sent' CHECK (status IN ('sent', 'accepted', 'declined', 'withdrawn')),
    invoice_id  TEXT NOT NULL DEFAULT '',
    created_at  TEXT NOT NULL,
    decided_at  TEXT
) STRICT;
CREATE INDEX quotes_account ON quotes(account_id, created_at);
CREATE TRIGGER quotes_account_gone AFTER DELETE ON accounts BEGIN
    DELETE FROM quotes WHERE account_id = OLD.id AND status = 'sent';
END;
