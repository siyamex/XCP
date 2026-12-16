# ADR-0125: The app catalogue, stage 1

- Status: accepted
- Date: 2026-12-16
- Feature: USR-APP-01 (one-click apps), after ADR-0060

## Context

ADR-0060 built the installer's engine, with WordPress as its only recipe. The goal is a catalogue of many apps. **This stage delivers the engine
changes the other apps need and five apps that were installed for real; it does not deliver hundreds.** More apps are added as one YAML file each,
and only after they pass `appcatalog.py`.

## Decision

- **Recipes are our own**: a short YAML file per app (id, name, category, tags, version, minimum PHP, a pinned https archive with its SHA-256,
  inputs, install and update steps). Descriptions and categories are written here; nothing is taken from another installer's scripts, text,
  icons or catalogue. The hash is computed from the vendor's download over https and, where the vendor publishes one, compared with it (phpMyAdmin
  does; MediaWiki, Joomla and Roundcube do not publish a checksum for the tarball, so theirs are computed). Nothing is fetched at install time that
  is not pinned.
- **Steps may write files** (`write: {path, content, mode}`): relative to the install folder, written as the account (`dd` on standard input,
  `chmod`, folders made with `install -d`), mode 0600, 0640 or 0644, at most 64 KiB. The content may hold secrets (a database password in an app's
  config file) and is never on a command line or in a log. The path is fixed text.
- **More values for recipes**: `origin` (scheme and host of the site), `urlpath` (its folder as a path), `rand.a` and `rand.b` (32 random
  characters, for an app's secret keys). An input may be declared `positional`: it may not start with a dash and can then stand first in an argument
  (`php maintenance/run.php install ... "{{wiki_name}}"`).
- **Requirements**: a recipe's `php_min` is checked against the account's PHP version; an account on an older one gets 409 `php_too_old`.
- **Database host**: the apps connect to `localhost`. An account whose databases are on an external MariaDB server (ADR-0118) is refused with
  409 `needs_local_database` for an app that needs a database (before, WordPress installed there with the wrong host). Move the databases first (ADR-0124).
- **Catalogue page**: apps are grouped by category, with a search over name, description and tags.
- **Only scriptable installs**: an app whose installer is web-only is not added. Secrets reach installers on standard input (Joomla asks for its
  two passwords when they are not given), or through files that the recipe deletes at once (MediaWiki's `--passfile`).

## The five apps

WordPress 7.1.5, phpMyAdmin 5.2.3, MediaWiki 1.47.1, Joomla 6.2.2 and Roundcube Webmail 1.6.22. Each was installed by a customer on the VM by
`appcatalog.py` (or `installer.py` for WordPress), the site fetched and shown to carry its name, the files checked to belong to the customer and the
admin password to be in no file, then uninstalled, leaving the folder empty and the database gone. Roundcube is the 1.6 line because 1.7 must be
served from its `public_html` subfolder, which an install folder cannot be.

## Not done

Hundreds of apps; apps needing zip or bz2 archives (the engine reads `.tar.gz` only), Composer-built apps (Composer's install-time downloads would
bypass the pinned hashes: a vendor tarball is needed), and apps with services of their own (search engines, queues); updates for apps without an
updater of their own (an overlay update that keeps config and uploads is not built: no update is shipped that could overwrite user data);
extension checks beyond what `xcp-install` puts on the server; the catalogue was not tried on an account on a node.
