-- B9 (ADR-0204): the panel's sign-in locks (an address or a username after too many failures), so a restart does not lift them.
-- Only locks are kept, not each failure: an attack must not turn into a write per try.
CREATE TABLE login_locks (
    key          TEXT PRIMARY KEY,   -- ip:<address> or user:<name>
    locked_until TEXT NOT NULL
) STRICT;
