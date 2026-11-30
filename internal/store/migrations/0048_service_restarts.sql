-- Automatic restarts of services found stopped (ADM-SVC-02).

CREATE TABLE service_restarts (
    id         TEXT PRIMARY KEY,
    service    TEXT NOT NULL,
    ok         INTEGER NOT NULL,  -- 1: running again
    detail     TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
) STRICT;

CREATE INDEX service_restarts_at ON service_restarts (service, created_at);
