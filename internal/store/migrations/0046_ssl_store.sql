-- SSL storage (ADM-SSL-03): certificates and keys the admin keeps to
-- install on any domain, like a wildcard bought once. The key is encrypted
-- with the master key, as for the domains' certificates.

CREATE TABLE ssl_store (
    id         TEXT PRIMARY KEY,
    label      TEXT NOT NULL,
    names      TEXT NOT NULL,  -- JSON array of the certificate's names
    issuer     TEXT NOT NULL,
    not_before TEXT NOT NULL,
    not_after  TEXT NOT NULL,
    cert_pem   TEXT NOT NULL,  -- the certificate, then its chain
    key_enc    BLOB NOT NULL,
    created_at TEXT NOT NULL
) STRICT;
