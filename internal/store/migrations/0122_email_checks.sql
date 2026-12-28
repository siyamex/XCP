-- Email verification and self-service email change (ADR-0206). A login's email counts as checked once a link mailed to it was
-- opened; a new address takes effect only then. Any other change of the address (an admin's, say) makes it unchecked again.
ALTER TABLE logins ADD COLUMN email_verified_at TEXT;
CREATE TABLE email_checks (
    token_hash TEXT PRIMARY KEY,
    login_id   TEXT NOT NULL REFERENCES logins(id) ON DELETE CASCADE,
    email      TEXT NOT NULL,
    created_at TEXT NOT NULL,
    expires_at TEXT NOT NULL
) STRICT;
CREATE INDEX email_checks_login ON email_checks(login_id);
CREATE TRIGGER logins_email_unchecked AFTER UPDATE OF email ON logins
    WHEN NEW.email IS NOT OLD.email AND NEW.email_verified_at IS OLD.email_verified_at
BEGIN
    UPDATE logins SET email_verified_at = NULL WHERE id = NEW.id;
END;
