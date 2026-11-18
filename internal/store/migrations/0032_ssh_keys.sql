-- An account's SSH public keys (USR-ADV-02); the agent writes them to the
-- account's ~/.ssh/authorized_keys.

CREATE TABLE ssh_keys (
    id          TEXT PRIMARY KEY,
    account_id  TEXT NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    public_key  TEXT NOT NULL,  -- "type base64 comment", as the agent writes it
    fingerprint TEXT NOT NULL,  -- SHA256:...
    created_at  TEXT NOT NULL,
    UNIQUE (account_id, fingerprint)
) STRICT;
