-- What each account used of the server over time (ADM-SVC-06, USR-DASH-09,
-- ADR-0073): one row per account per sample, a few minutes apart. The
-- amounts of CPU, I/O and limit hits are what was used since the sample
-- before; memory and processes are what there were when it was taken.
-- -1 is a counter the host does not keep.

CREATE TABLE usage_samples (
    account_id   TEXT NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    at           INTEGER NOT NULL,                 -- unix seconds
    seconds      INTEGER NOT NULL,                 -- the time since the sample before
    cpu_ms       INTEGER NOT NULL DEFAULT 0,       -- CPU time used
    throttled_ms INTEGER NOT NULL DEFAULT 0,       -- CPU time held back by the limit
    mem_bytes    INTEGER NOT NULL DEFAULT -1,
    mem_hits     INTEGER NOT NULL DEFAULT 0,       -- times the memory limit was reached
    oom_kills    INTEGER NOT NULL DEFAULT 0,
    pids         INTEGER NOT NULL DEFAULT -1,
    pid_hits     INTEGER NOT NULL DEFAULT 0,       -- times a process could not start
    read_bytes   INTEGER NOT NULL DEFAULT -1,
    write_bytes  INTEGER NOT NULL DEFAULT -1,
    PRIMARY KEY (account_id, at)
) STRICT, WITHOUT ROWID;

CREATE INDEX usage_samples_at ON usage_samples (at);
