-- Anonymous FTP (USR-FTP-04, ADR-0197): the accounts that serve their
-- public_ftp to anonymous visitors on their dedicated addresses.

CREATE TABLE ftp_anonymous (
    account_id TEXT PRIMARY KEY REFERENCES accounts (id) ON DELETE CASCADE,
    created_at TEXT NOT NULL
) STRICT;
