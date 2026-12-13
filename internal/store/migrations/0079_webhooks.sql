-- Webhooks (RSL-DEV-02, ADR-0105): a reseller (or the admin) gets a signed POST when something
-- happens to one of its accounts.
CREATE TABLE webhooks (
    id            TEXT PRIMARY KEY,
    owner_id      TEXT NOT NULL DEFAULT '',
    url           TEXT NOT NULL,
    secret_sealed BLOB NOT NULL,
    events        TEXT NOT NULL,
    enabled       INTEGER NOT NULL DEFAULT 1,
    fails         INTEGER NOT NULL DEFAULT 0,
    last_at       TEXT,
    last_status   INTEGER NOT NULL DEFAULT 0,
    last_error    TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL
) STRICT;
CREATE INDEX webhooks_owner ON webhooks(owner_id);

CREATE TABLE webhook_deliveries (
    id          TEXT PRIMARY KEY,
    webhook_id  TEXT NOT NULL REFERENCES webhooks(id) ON DELETE CASCADE,
    event       TEXT NOT NULL,
    payload     TEXT NOT NULL,
    status      TEXT NOT NULL DEFAULT 'pending',
    attempts    INTEGER NOT NULL DEFAULT 0,
    http_status INTEGER NOT NULL DEFAULT 0,
    detail      TEXT NOT NULL DEFAULT '',
    created_at  TEXT NOT NULL,
    done_at     TEXT
) STRICT;
CREATE INDEX webhook_deliveries_hook ON webhook_deliveries(webhook_id, created_at);
