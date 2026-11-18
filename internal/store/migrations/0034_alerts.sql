-- Admin alerts (ADM-NOT-01, ADM-NOT-02, ADR-0044): who is told, and what
-- is or was wrong. The thresholds are one JSON setting ("alerts").

CREATE TABLE alert_contacts (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL,
    channel    TEXT NOT NULL CHECK (channel IN ('email', 'webhook', 'slack', 'discord', 'telegram')),
    target_enc BLOB NOT NULL,          -- sealed: the address, URL or bot token and chat
    hint       TEXT NOT NULL,          -- what the panel shows of the target
    kinds      TEXT NOT NULL,          -- JSON list of alert kinds; [] = all
    enabled    INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL
) STRICT;

CREATE TABLE alerts (
    id          TEXT PRIMARY KEY,
    kind        TEXT NOT NULL,
    key         TEXT NOT NULL,         -- what it is about (a service, a mount, an account)
    severity    TEXT NOT NULL CHECK (severity IN ('warning', 'critical')),
    subject     TEXT NOT NULL,
    detail      TEXT NOT NULL,
    opened_at   TEXT NOT NULL,
    last_seen   TEXT NOT NULL,
    resolved_at TEXT
) STRICT;

CREATE UNIQUE INDEX alerts_open ON alerts (kind, key) WHERE resolved_at IS NULL;
CREATE INDEX alerts_resolved ON alerts (resolved_at);
