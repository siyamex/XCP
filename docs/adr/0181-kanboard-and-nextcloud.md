# ADR-0181: Kanboard and Nextcloud in the app installer

- Status: accepted
- Date: 2026-12-23
- Feature: TODO-whmcs-parity B2

## Context

ADR-0175 left Nextcloud out because its command line installer takes the passwords as arguments, and Kanboard because it makes an
admin/admin user that has to be changed. Both are often asked for.

## Decision

- **Kanboard 1.2.60** (MySQL). The GitHub tag archive carries `vendor/`; its SHA-256 was computed from the https download (none is
  published). A file step writes the database settings to `data/config.php` (0600), which Kanboard reads first and its own
  `data/.htaccess` closes to the web. A `php -r` step loads Kanboard's bootstrap, which makes the tables and admin/admin, and gives user 1
  the chosen name and the password read from standard input. admin/admin no longer signs in.
- **Nextcloud 35.0.4** (MySQL). The archive is pinned by the SHA-256 Nextcloud publishes next to it. A `php -r` step reads the database
  and admin passwords from standard input, puts them in `$_SERVER["argv"]` and runs `occ maintenance:install` in the same process, so no
  command line shows them. Two more steps add the domain to `trusted_domains` and set `overwrite.cli.url`. The data folder is `data/` in
  the install; the installer's `.htaccess` closes it (403 over the web).
- Both are in the e2e catalogue run (`test/e2e/install/appcatalog.py`). Neither is cloneable yet (ADR-0180).

Left for later, for the reasons in ADR-0175: Matomo, MyBB and Dolibarr (web installers only), Drupal (its CLI installer is for
development), Moodle (a data folder outside the web root, and its own cron), PrestaShop (a zip inside a zip), OpenCart, Concrete CMS,
Backdrop, YOURLS. Each can follow the Nextcloud pattern once someone has run its installer that way on a real server.

## Consequences

- The catalogue has thirteen apps (phpBB stays out, ADR-0175).
- Nextcloud's download is about 250 MB; the installer keeps it in its cache, checked by SHA-256, like every archive.
- Both were installed on the test server, signed in to with the chosen password, and uninstalled by the e2e run.
