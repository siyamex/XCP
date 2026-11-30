# ADR-0056: Composer from Ubuntu, WP-CLI from its release with the published checksum

- Status: accepted
- Date: 2026-11-30
- Feature: USR-APP-07 (Composer and WP-CLI in the shell and as one-click
  actions)

## Context

Customers expect `composer` and `wp` in SSH and the web terminal, and they
want buttons for common work: installing a project's dependencies and
updating WordPress. Composer is in Ubuntu's archive; WP-CLI is not. The
other downloads the installer makes (phpMyAdmin, Roundcube) are pinned by
version and by a SHA-256 written into XCP's code (07-security.md §10).

## Decision

- **Composer** comes from Ubuntu's `composer` package.
- **WP-CLI** is installed as `/usr/local/bin/wp`, the pinned 2.12.0 phar
  from GitHub.
  - The installer checks the download against the SHA-512 file that the
    project publishes next to the release, fetched over HTTPS from the same
    place.
  - The phar must also start like a PHP archive.
  - The installed version is recorded in
    `/usr/local/share/xcp/wp-cli.version`. A new pinned version is
    installed on the next run.
- **Optional tools.** If either cannot be installed, the installer warns
  and goes on. The panel then reports the tool as not installed.
- **One-click actions** are a fixed list per tool, never free text. The
  list is `agent.ToolActions`:
  - Composer: install, update, dump-autoload, validate, version.
  - WP-CLI: core version, update and update-db; update all plugins or
    themes; list plugins; verify checksums; flush the cache; version.
- **How an action runs.**
  - The agent starts it with `systemd-run` as the account's user, in the
    account's slice, so its limits apply.
  - `NoNewPrivileges` is set and it is stopped after 10 minutes.
  - It runs in a folder below the home folder, with HOME and
    COMPOSER_HOME in the home.
  - The panel runs it as a job and keeps the last 64 KB of output in the
    job's result.
- **Who may use them.** Accounts whose feature list has "apps", and admins
  for their own accounts.

## Consequences

- The WP-CLI checksum proves that the file is the one the project
  published. If GitHub served both files tampered, the check would not
  notice; the HTTPS connection to GitHub is the trust. This is weaker than
  a pin in XCP's code. A later change can move the SHA-512 into the code
  when releases are prepared.
- Composer runs the scripts of the project's `composer.json`. A customer
  can run those anyway through SSH or cron, so the actions give them no
  more power than they already have.
