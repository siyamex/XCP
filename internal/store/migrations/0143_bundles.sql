-- ADR-0238: offers of the admins' store: a package on a cycle with add-ons and a coupon, ordered as one.
CREATE TABLE store_bundles (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL,
    blurb      TEXT NOT NULL DEFAULT '',
    package_id TEXT NOT NULL,
    cycle      TEXT NOT NULL,
    addon_ids  TEXT NOT NULL DEFAULT '[]',
    coupon     TEXT NOT NULL DEFAULT '',          -- applied for the buyer; never shown on the store page
    created_at TEXT NOT NULL
) STRICT;
