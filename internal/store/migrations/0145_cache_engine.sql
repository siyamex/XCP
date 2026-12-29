-- ADR-0240: the account's cache is Redis or Memcached.
ALTER TABLE account_redis ADD COLUMN engine TEXT NOT NULL DEFAULT 'redis' CHECK (engine IN ('redis', 'memcached'));
