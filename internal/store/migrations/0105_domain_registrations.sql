-- Domain registrars (ADR-0177): each domain sold here, until when it is paid for, and where it was registered ('' by hand). Domain orders
-- now keep how many years they are for, and the holder's details (buyer), which a registrar needs.
CREATE TABLE domain_registrations (
    domain        TEXT PRIMARY KEY,
    email         TEXT NOT NULL,
    account_id    TEXT NOT NULL DEFAULT '',
    buyer         TEXT NOT NULL DEFAULT '',
    registrar     TEXT NOT NULL DEFAULT '',
    status        TEXT NOT NULL CHECK (status IN ('active', 'expired')),
    registered_at TEXT NOT NULL,
    expires_at    TEXT NOT NULL
) STRICT;
CREATE INDEX domain_registrations_expiry ON domain_registrations(status, expires_at);
ALTER TABLE orders ADD COLUMN years INTEGER NOT NULL DEFAULT 1;
