-- A customer's own Apache directives for a domain (USR-DOM-10, ADR-0087), kept
-- apart from the admin's (domain_web_includes) so neither can read or replace
-- the other's. They go with their domain.
CREATE TABLE domain_user_includes (
    domain_id  TEXT PRIMARY KEY REFERENCES domains (id) ON DELETE CASCADE,
    content    TEXT NOT NULL,
    updated_at TEXT NOT NULL
) STRICT;
