# ADR-0065: A Redis of its own per account

- Status: accepted
- Date: 2026-12-02
- Feature: USR-DB-09 (Redis per account: private Unix socket, memory limit)

## Context

WordPress and other PHP applications run faster with an object cache.
One Redis shared by every account would let accounts read each other's
keys. So each account that wants Redis gets its own.

## Decision

- **Install.** xcp-install installs `redis-server`, and `php-redis` for
  the PHP versions it installs.
  - Ubuntu's shared `redis-server.service` is disabled when xcp-install
    installs `redis-server` itself, so nothing listens on port 6379. A
    redis-server that was there before is left as the admin set it up.
- **One systemd unit per account**, `xcp-redis-<user>.service`:
  - It runs `redis-server` as the account, in the account's slice (its
    CPU and memory limits), with `NoNewPrivileges` and `PrivateTmp`.
  - **No TCP.** `port 0`. The only way in is the socket
    `~/.redis/redis.sock`, in a folder of mode 0700, so only the account's
    own processes (its PHP-FPM pool, cron, SSH) can connect.
  - **A cache.** `maxmemory` is what the customer chose, with
    `allkeys-lru` eviction. Nothing is written to disk: `save ""`,
    `appendonly no`.
  - The configuration is root's (`/etc/xcp/redis/<user>.conf`), so the
    account cannot raise its memory or turn persistence on through it.
    `CONFIG` is renamed away, so it cannot do so through Redis either.
- **The panel.**
  - A customer with the `redis` feature turns Redis on, with a memory of 8
    MB up to the admin's maximum: setting `redis.max_mb`, default 128.
  - They see whether it runs, how much memory it uses and how many keys it
    holds, and can flush it.
  - The page shows the socket path for the application's configuration.
- **Account life.** A suspended account's Redis is stopped. Terminating
  the account removes the unit and the configuration.

## Consequences

- Each running Redis takes a few MB besides its data.
- Applications must speak to a Unix socket. WordPress' Redis Object Cache
  plugin and PhpRedis do.
