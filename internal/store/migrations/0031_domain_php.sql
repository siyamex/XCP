-- A domain's own PHP version and php.ini values (USR-DOM-09, USR-WEB-02).
-- A domain without a row uses the account's version and the defaults.

CREATE TABLE domain_php (
    domain_id  TEXT PRIMARY KEY REFERENCES domains (id) ON DELETE CASCADE,
    version    TEXT NOT NULL,  -- '' = the account's
    ini        TEXT NOT NULL,  -- JSON object
    updated_at TEXT NOT NULL
) STRICT;
