# ADR-0039: A domain's own PHP version and php.ini values

Status: accepted (2026-11-18)

## Context

USR-DOM-09 and USR-WEB-02: a domain runs another PHP version than the rest
of its account, or with other php.ini values. Until now an account had one
PHP-FPM pool, of its version (ADR-0004).

## Decision

- **Pools by version and values.** Domains that use the account's version
  and no values of their own share the account's pool, which stays exactly
  as before (same name, same socket). Every other combination of version
  and values gets a pool `xcp-<user>-<hash>`, with the hash of the version
  and the sorted values, so a domain keeps its pool and socket while its
  choice stays the same, and two domains with the same choice share one.
  The pools of one version are in that version's one file per account, so
  the files the agent writes and removes do not change.
- **Values.** A fixed list of 13 settings (memory_limit, max_execution_time,
  display_errors, date.timezone, ...), each with a pattern and bounds, in
  `agent.PHPIniKeys`; the agent checks them again before rendering. They are
  written as `php_value`, so the application can still change them at run
  time. The server's `php_admin_value` lines (open_basedir, temp folders,
  upload limits) are in every pool and cannot be overridden: tested on a
  VM, a customer's `.htaccess` with `SetEnv PHP_ADMIN_VALUE` does not change
  them either.
- **Versions.** Only versions the package allows and the server has. The
  agent refuses a version that is not installed.
- **Storage.** `domain_php` (migration 0031); an empty choice deletes the
  row. It is account data and goes with backups. An alias uses the settings
  of the domain it shows.

## Consequences

- Each extra pool may start up to the package's worker limit, so a site
  with many differing domains can run more PHP processes than before.
- A free text field (".user.ini style") is not offered: the fixed list
  covers what applications ask for, and PHP still reads `.user.ini` files
  in the document root for the rest.

## Not done

- A global php.ini editor for each version (ADM-WEB-05).
