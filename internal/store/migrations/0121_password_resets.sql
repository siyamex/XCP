-- Self-service password reset (ADR-0205): a token mailed to the login's address, kept only as its hash, used once, for an hour.
CREATE TABLE password_resets (
    token_hash TEXT PRIMARY KEY,
    login_id   TEXT NOT NULL REFERENCES logins(id) ON DELETE CASCADE,
    created_at TEXT NOT NULL,
    expires_at TEXT NOT NULL
) STRICT;
CREATE INDEX password_resets_login ON password_resets(login_id);
