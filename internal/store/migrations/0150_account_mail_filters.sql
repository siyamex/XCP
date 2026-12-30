-- Mail filter rules for every mailbox of an account, before each mailbox's own (ADR-0252). JSON of package mail's Filters.
CREATE TABLE account_mail_filters (
    account_id TEXT PRIMARY KEY REFERENCES accounts (id) ON DELETE CASCADE,
    data       TEXT NOT NULL,
    updated_at TEXT NOT NULL
) STRICT;
