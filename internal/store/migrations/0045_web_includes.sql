-- The admin's custom Apache directives (ADM-WEB-03, ADR-0054): for every
-- virtual host of an account, or of one domain. The global ones are a
-- setting. They go with their account or domain.

CREATE TABLE account_web_includes (
    account_id TEXT PRIMARY KEY REFERENCES accounts (id) ON DELETE CASCADE,
    content    TEXT NOT NULL,
    updated_at TEXT NOT NULL
) STRICT;

CREATE TABLE domain_web_includes (
    domain_id  TEXT PRIMARY KEY REFERENCES domains (id) ON DELETE CASCADE,
    content    TEXT NOT NULL,
    updated_at TEXT NOT NULL
) STRICT;
