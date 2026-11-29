-- A mailbox's own filters (USR-MAIL-07): rules or a Sieve script written by
-- hand, as JSON (package mail's Filters). No row: no filters.

CREATE TABLE mailbox_filters (
    mailbox_id TEXT PRIMARY KEY REFERENCES mailboxes (id) ON DELETE CASCADE,
    data       TEXT NOT NULL,
    updated_at TEXT NOT NULL
) STRICT;
