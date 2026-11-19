-- Passkeys (WebAuthn) of logins (ADR-0048): a second factor after the
-- password, or a sign-in on their own (user verification is required).

CREATE TABLE passkeys (
    id            TEXT PRIMARY KEY,
    login_id      TEXT NOT NULL REFERENCES logins (id) ON DELETE CASCADE,
    name          TEXT NOT NULL,
    credential_id BLOB NOT NULL UNIQUE,
    credential    TEXT NOT NULL,  -- the WebAuthn credential record (public key, sign count, flags), JSON
    rp_id         TEXT NOT NULL,  -- the host name it was made for
    created_at    TEXT NOT NULL,
    last_used_at  TEXT
) STRICT;

CREATE INDEX passkeys_login ON passkeys (login_id);
