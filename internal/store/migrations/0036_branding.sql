-- White-label branding (ADM-UI-01, ADR-0046): the admin's (owner '') for
-- everyone, a reseller's over it for itself and its customers.

CREATE TABLE branding (
    owner_id      TEXT PRIMARY KEY,           -- '' = the admin; else the reseller's login
    product_name  TEXT NOT NULL DEFAULT '',
    color         TEXT NOT NULL DEFAULT '',   -- #rrggbb or ''
    footer        TEXT NOT NULL DEFAULT '',
    login_message TEXT NOT NULL DEFAULT '',   -- the admin's only: the login page
    custom_css    TEXT NOT NULL DEFAULT '',
    logo          BLOB,
    logo_type     TEXT NOT NULL DEFAULT '',
    favicon       BLOB,
    favicon_type  TEXT NOT NULL DEFAULT '',
    updated_at    TEXT NOT NULL
) STRICT;
