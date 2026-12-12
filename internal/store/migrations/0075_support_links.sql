-- Temporary support access (ADM-SUP-02, ADR-0101): a link that gives a helper a
-- time-limited staff login with some areas of the admin's panel.
CREATE TABLE support_links (
    id         TEXT PRIMARY KEY,
    token_hash BLOB NOT NULL UNIQUE,
    login_id   TEXT NOT NULL,
    note       TEXT NOT NULL DEFAULT '',
    areas      TEXT NOT NULL,
    created_by TEXT NOT NULL,
    created_at TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    used_at    TEXT,
    used_ip    TEXT NOT NULL DEFAULT '',
    revoked_at TEXT
) STRICT;
