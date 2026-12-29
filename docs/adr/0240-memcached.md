# ADR-0240: Memcached as the other engine of the account's cache

- Status: accepted
- Date: 2026-12-29
- Feature: USR-DB-09 (Memcached, left out by ADR-0065)

## Context

ADR-0065 gives each account a Redis of its own. Some applications and plugins (W3 Total Cache and other
older PHP caches) speak only Memcached.

## Decision

- The account's cache has an **engine**, `redis` or `memcached` (`account_redis.engine`, migration 0145,
  default `redis`). One runs at a time: applying one removes the other's unit, so switching empties the
  cache. Memory, the admin's maximum, the `redis` feature, suspension and termination are the same as for
  Redis.
- **Memcached runs as the account** in `xcp-memcached-<user>.service`, in the account's slice. It listens only
  on `~/.memcached/memcached.sock` (`-s`, mode 0700, in a folder of mode 0700). With `-s`, memcached opens no
  TCP or UDP port.
  - The whole configuration is on the command line of root's unit, with `-m <MB>`.
  - Memcached has no `CONFIG` to rename away, and its `cache_memlimit` command can raise the limit. So the unit
    also sets `MemoryMax` to the size plus a quarter plus 16 MB, which the account cannot change.
- The agent reads `stats` (bytes, curr_items, limit_maxbytes) and sends `flush_all` over the socket itself. No
  client program is needed, and root may use the socket.
- The API keeps its paths (`/accounts/{id}/redis`). `engine` is in the state and is optional in the PUT: left
  out, the engine stays as it is. The page gets an Engine choice and a PHP example for Memcached.
- xcp-install installs `memcached` and `php-memcached` on Debian and Ubuntu, and keeps the shared
  `memcached.service` off, as it does for Redis.

## Consequences

- On AlmaLinux and Rocky, Memcached is not installed. That is the same as Redis per account there (stage 1
  of ADR-0167).
- The account can lower its Memcached's memory with `cache_memlimit`, or raise it up to the unit's
  `MemoryMax`, where the kernel stops it. Either way it affects only that account.
