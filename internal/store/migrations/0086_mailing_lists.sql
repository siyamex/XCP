-- Mailing lists (USR-MAIL-14, ADR-0117): which account a Mailman list belongs to. Mailman holds the list itself.
CREATE TABLE mailing_lists (
    id         TEXT PRIMARY KEY,
    account_id TEXT NOT NULL, -- no foreign key: the lists of a terminated account are removed from Mailman after the account row is gone
    domain     TEXT NOT NULL,
    name       TEXT NOT NULL,
    created_at TEXT NOT NULL,
    UNIQUE (domain, name)
) STRICT;
CREATE INDEX mailing_lists_account ON mailing_lists (account_id);
