-- Uptime checks (USR-STAT-06, ADR-0103): the panel fetches a page of a domain
-- every minute and tells the account's email when it stops answering.
CREATE TABLE uptime_checks (
    id          TEXT PRIMARY KEY,
    account_id  TEXT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    domain_id   TEXT NOT NULL UNIQUE REFERENCES domains(id) ON DELETE CASCADE,
    path        TEXT NOT NULL DEFAULT '/',
    enabled     INTEGER NOT NULL DEFAULT 1,
    state       TEXT NOT NULL DEFAULT 'unknown',
    fails       INTEGER NOT NULL DEFAULT 0,
    down_since  TEXT,
    last_at     TEXT,
    last_status INTEGER NOT NULL DEFAULT 0,
    last_ms     INTEGER NOT NULL DEFAULT 0,
    last_error  TEXT NOT NULL DEFAULT '',
    created_at  TEXT NOT NULL
) STRICT;
CREATE INDEX uptime_checks_account ON uptime_checks(account_id);

CREATE TABLE uptime_samples (
    check_id TEXT NOT NULL REFERENCES uptime_checks(id) ON DELETE CASCADE,
    at       TEXT NOT NULL,
    ok       INTEGER NOT NULL,
    status   INTEGER NOT NULL,
    ms       INTEGER NOT NULL
) STRICT;
CREATE INDEX uptime_samples_check ON uptime_samples(check_id, at);
