-- The key of a domain's last certificate request (USR-SSL-04), kept
-- encrypted until the certificate the authority issues is uploaded.

CREATE TABLE ssl_pending_keys (
    domain_id  TEXT PRIMARY KEY REFERENCES domains (id) ON DELETE CASCADE,
    key_enc    BLOB NOT NULL,
    created_at TEXT NOT NULL
) STRICT;
