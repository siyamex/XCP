-- Certificates of the nodes' host names (ADR-0159): issued by AutoSSL through the node, so phpMyAdmin, mail and FTP on a node have a trusted
-- certificate. One per node; the key is sealed with the master key, as every certificate's.
CREATE TABLE node_host_certs (
    node_id    TEXT PRIMARY KEY REFERENCES nodes (id) ON DELETE CASCADE,
    hostname   TEXT NOT NULL,
    not_after  TEXT NOT NULL,
    cert_pem   TEXT NOT NULL,
    key_enc    BLOB NOT NULL,
    created_at TEXT NOT NULL
) STRICT;
