-- ADR-0234: files a store offers its customers, to all of them or to those with a package or an add-on.
CREATE TABLE downloads (
    id          TEXT PRIMARY KEY,
    seller_id   TEXT NOT NULL DEFAULT '',          -- '' the admins' store, else the reseller's login id
    title       TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    file_name   TEXT NOT NULL,
    size        INTEGER NOT NULL,
    data        BLOB NOT NULL,
    package_id  TEXT NOT NULL DEFAULT '',          -- '' any package
    addon_id    TEXT NOT NULL DEFAULT '',          -- '' no add-on needed
    created_at  TEXT NOT NULL
) STRICT;
CREATE INDEX downloads_seller ON downloads(seller_id, created_at);
