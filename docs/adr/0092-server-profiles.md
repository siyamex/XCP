# ADR-0092: Server profiles

- Status: accepted
- Date: 2026-12-08
- Feature: ADM-SRV-09 (server profiles: minimal / web-only / mail-only / DNS-only / full)

## Context

The installer put every service on the server unless told otherwise with a
`--no-*` flag per service. A host that wants a mail server on one machine and
the websites on another had to know which four flags to pass, and a mistake in
one of them left a service nobody wanted listening on the internet.

## Decision

- **`xcp-install --profile <name>`** picks the roles at once: `minimal` (the
  panel and its agent only), `web` (Apache, PHP-FPM, MariaDB, phpMyAdmin and
  FTP), `mail` (Postfix, Dovecot, Rspamd), `dns` (PowerDNS) and `full`
  (everything; what no flag at all gives). `--profile list` prints them. Names
  are case-insensitive; an unknown one fails before anything is changed.
- **The `--no-*` flags still work**, with or without a profile, and take a role
  out of the profile (`--profile full --no-mail`). A flag cannot add a role.
- **Roles are turned on by installing, never off by removing.** Running the
  installer again with a larger profile adds the services that are missing and
  leaves the rest as it is, as the installer always has; a smaller profile
  skips installing and does not remove a service that is there, since removing
  a database or a mail server deletes customers' data. Taking a role away is
  the admin's decision, made by hand on the server.
- A profile is a set of the existing switches (`Options.No*`) and adds no new
  state: the panel keeps finding out which services exist as it did, and its
  pages for a missing service answer that none is installed.

## Consequences

- The skipped sections of the installer's output still say `skipped (--no-web)`
  when a profile caused it; the meaning is the same.
- Not done: removing a role from a running server, and a panel page that
  switches roles (it would have to install packages from the web page).
