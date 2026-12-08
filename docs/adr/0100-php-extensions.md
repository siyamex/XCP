# ADR-0100: PHP extensions per account

- Status: accepted
- Date: 2026-12-08
- Feature: USR-WEB-03 (PHP extensions on/off, from the admin-allowed list)

## Context

PHP-FPM reads its extensions once, when the master process starts; a pool cannot
load or unload one (`php_admin_value` cannot, `dl()` is off in FPM). All accounts
shared one master per PHP version, so extensions could only be a server-wide
choice (ADM-WEB-04).

## Decision

- **The admin allows names** (server setting `php.user_extensions`, a comma
  separated list; empty: none) and **the package allows the feature**
  (`php_extensions`, off in the default list). A customer turns on an installed
  extension that is not loaded by default, or turns off one that is, only from
  that list; the list also bounds what is applied, so removing a name from it takes
  effect at once (the choice is kept).
- **An account with any choice gets a PHP-FPM master of its own**, per PHP version
  it uses: `xcp-fpm-<user>-<version>.service`, started with
  `PHP_INI_SCAN_DIR=/etc/xcp/fpm/<user>/<version>/conf.d`, its own `php-fpm.conf` and
  its pools (`pool.d/`), the same sockets as before so Apache's configuration does
  not change. The ini folder holds the shared version's ini files without the
  extensions turned off, plus those turned on (with their priority). Accounts with
  no choice stay in the shared master, unchanged.
- **Tried first, applied in order**: the choice is applied to the account's websites
  before it is saved (`php-fpm -t` with its own folder), so one that does not load
  cannot break later changes (409 `check_failed`). A master that is no longer wanted
  is stopped and removed *before* the shared one takes its pools back, and a new one
  starts *after* the shared one let go of them, since both use the same socket
  names. Extensions are read at start, so a changed choice restarts the master
  (reload is for pools only).
- **Removed** when the choice is cleared, the package loses the feature, the
  account is suspended (it runs no PHP) or terminated.
- Cost: one more `php-fpm` master per account and version that uses this (a
  few MB, and its pools' workers as before); the page says so.

## Consequences

- Extensions that other extensions need (`pdo` for `pdo_mysql`) are the admin's
  to keep off the list or to explain; the ini priority is kept, but dependencies are not
  checked. A choice PHP refuses is refused with its message.
- The unit is not in the account's slice: it runs as a system service, like
  the shared master (the pools' own limits and `open_basedir` are the same); a per-account
  slice for PHP is a separate piece of work.
- Not done: per-domain choices (it is per account and PHP version), installing
  extensions from the panel (ADM-WEB-04 is for that), and a check of dependencies.
