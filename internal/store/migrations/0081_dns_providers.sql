-- External DNS providers (ADM-DNS-08, ADR-0107): a zone can also be kept at a provider such as Cloudflare.
CREATE TABLE dns_providers (
    id           TEXT PRIMARY KEY,
    name         TEXT NOT NULL UNIQUE,
    kind         TEXT NOT NULL,
    token_sealed BLOB NOT NULL,
    account_id   TEXT NOT NULL DEFAULT '',
    created_at   TEXT NOT NULL
) STRICT;

CREATE TABLE dns_zone_providers (
    zone_id        TEXT PRIMARY KEY REFERENCES dns_zones(id) ON DELETE CASCADE,
    provider_id    TEXT NOT NULL REFERENCES dns_providers(id),
    remote_zone_id TEXT NOT NULL DEFAULT '',
    name_servers   TEXT NOT NULL DEFAULT '[]',
    last_at        TEXT,
    last_error     TEXT NOT NULL DEFAULT '',
    records        INTEGER NOT NULL DEFAULT 0,
    extra          INTEGER NOT NULL DEFAULT 0,
    skipped        INTEGER NOT NULL DEFAULT 0,
    created_at     TEXT NOT NULL
) STRICT;
CREATE INDEX dns_zone_providers_provider ON dns_zone_providers(provider_id);
