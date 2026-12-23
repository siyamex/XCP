# ADR-0183: YOURLS and Backdrop CMS in the app installer

- Status: accepted
- Date: 2026-12-23
- Feature: TODO-whmcs-parity B2

## Context

ADR-0181 left YOURLS and Backdrop for later: neither had been run through its installer without a browser on a real server.

## Decision

- **YOURLS 1.10.6** (MySQL, admin at `/admin/`). The GitHub tag archive has no published checksum; its SHA-256 was computed from the
  https download. A file step writes `user/config.php` (0600) with the database settings, the site address and a random cookie key. A
  `php -r` step reads the admin password from standard input and puts only its hash (YOURLS's own `phpass:` form) in that file. A last
  step loads YOURLS as its own installer does and makes the `.htaccess` and the tables. It does not ask `yourls_is_installed()`, which
  answers from an option cache read before the tables existed.
- **Backdrop CMS 1.35.2** (MySQL, admin at `/user/login`). The release zip is pinned by the SHA-256 GitHub publishes with it. A
  `php -r` step reads both passwords from standard input and runs `core/scripts/install.sh` in the same process; no command line shows
  them. Two more steps undo what the command line installer gets wrong for this server:
  - it records `/tmp` as the temporary folder, which the site's PHP-FPM pool may not open (`open_basedir`), so CSS aggregation and a
    failed sign-in ended in a fatal error; the step sets the account's own `tmp`;
  - `files/.htaccess` turns off `ExecCGI` and `Includes`, which our vhosts do not let a `.htaccess` change (an error for every file); the
    step keeps `Options -Indexes` and the lines that stop scripts. The installer did not see Apache, so it wrote no `.htaccess` in the
    configuration folders; the step writes Backdrop's private one there (403 over the web).
- An `email` input now also refuses `$ { } \ ' "` and the backtick, because recipes put the address inside PHP strings.
- Both are in the e2e catalogue run. Neither is cloneable yet (ADR-0180).

## Consequences

- The catalogue has fifteen apps.
- If Backdrop later makes another private folder (backups, private files), its `.htaccess` has the old Options line: Apache answers
  that folder with an error instead of 403, which still serves nothing from it.
- Still left: Matomo, MyBB and Dolibarr (web installers only), Drupal, Moodle, PrestaShop, OpenCart, Concrete CMS.
