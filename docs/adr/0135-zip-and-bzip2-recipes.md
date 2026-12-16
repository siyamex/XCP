# ADR-0135: Zip and tar.bz2 archives in recipes, and Grav

- Status: accepted
- Date: 2026-12-16
- Feature: USR-APP-01, after ADR-0125 and ADR-0126

## Context

Many apps ship only as a zip (Grav, Matomo, Drupal's alternative) or a tar.bz2 (Nextcloud). ADR-0125 and ADR-0126 left that as the next engine step.

## Decision

- A recipe may pin a `.tar.gz`/`.tgz`, a `.tar.bz2` or a `.zip` (https, SHA-256, as before).
- **One extraction for every kind.** gzip stays with tar. A bzip2 or zip archive is read by the agent (Go's `compress/bzip2` and `archive/zip`) and
  handed to the **same tar** as a plain tar stream, so the account's own tar with `--no-same-owner`, `--no-same-permissions` and its refusal of `..`,
  absolute and linked paths does the writing. No `unzip` or `bzip2` is needed on the server (Ubuntu has no bzip2 by default).
- **A zip is turned into a tar by rules**: symlinks, devices and pipes are refused (the whole archive fails); modes are cut to 0755 at most, never
  group or world writable, no setuid; a member must be the size it declares; at most 200 000 members and 2 GiB unpacked (by the declared sizes
  first, then by the bytes copied), which stops a zip bomb. A bzip2 stream is cut at 2 GiB.
- **Grav** (the `grav-admin` zip, 2.2.45, PHP 8.3) is the first zip recipe: a flat-file CMS with no database. The recipe writes the site title; the
  owner makes the admin account on the first visit to `/admin`, so no password is set or kept.

## Not done

- No `.tar.xz`, `.7z` or `.rar`. Archive kinds are decided by the file name in the URL.
- The 2 GiB bound is a constant, not a per-recipe setting; a bigger app does not fit yet.
- A gzip tar is still unpacked by tar without a size bound (as in ADR-0125): its download is capped at 512 MB, its expansion is not.
- Tested with the real tar on Linux: a zip with a `..`, an absolute path and a setuid, world-writable file; a zip with a symlink; a 2 GiB zip bomb;
  a bzip2 fixture. Grav installed by a customer on the VM (`appcatalog.py`). Not tried: Grav on another PHP version, on a node, or in the CI container.

## Also in this change: recipes may name PHP extensions they need

Grav's first run showed a "problems" page because the VM's PHP had no `gd` or `zip`. A recipe may now list `php_ext`; an install is refused before
it starts with 409 `php_extension_missing` (not installed; the message names the package) or `php_extension_off` (installed but switched off), using the
extension list of the account's PHP version. The installer's one-time package list for a new server now includes php-gd, php-zip, php-curl and
php-intl (already-installed servers are not changed). Shortcut: an account on a node is judged by the controller's PHP.
