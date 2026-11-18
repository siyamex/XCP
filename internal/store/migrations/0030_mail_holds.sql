-- Accounts whose outgoing mail is held (ADM-MAIL-04): set by hand, or by
-- the panel when too much of the account's mail bounced or was deferred.
-- xcp-mailpolicy defers the account's mail while it has a row.

CREATE TABLE mail_holds (
    account_id TEXT PRIMARY KEY REFERENCES accounts (id) ON DELETE CASCADE,
    reason     TEXT NOT NULL,
    held_by    TEXT NOT NULL,  -- a login ID, or 'auto'
    held_at    TEXT NOT NULL
) STRICT;
