-- Demo mode (ADM-ACC-13, ADR-0102): a read-only account for showcases.
ALTER TABLE accounts ADD COLUMN demo INTEGER NOT NULL DEFAULT 0 CHECK (demo IN (0, 1));
