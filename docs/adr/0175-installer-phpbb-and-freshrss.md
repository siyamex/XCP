# ADR-0175: phpBB and FreshRSS in the app installer

- Status: accepted
- Date: 2026-12-22
- Feature: TODO-whmcs-parity B2

## Context

The catalogue had nine apps. Customers comparing XCP with other panels expect a forum and the common self-hosted tools. A recipe must run
the app's own installer without a password on any command line (ADR-0060), pin the release by SHA-256, and need no Composer or service of
its own.

## Decision

- **phpBB 3.3.20** (MySQL). phpBB's command line installer reads an answers file. One `php -r` step reads the admin password, database
  password and email from standard input, writes the file 0600 under `install/`, deletes it from a shutdown function whatever happens, and
  runs `install/phpbbcli.php` in the same process. The next step removes `install/`, without which phpBB shows only its admin panel. The
  SHA-256 is the one phpBB publishes next to the download.
- **FreshRSS 1.31.0** (SQLite). `cli/do-install.php` takes no secret. Its `create-user.php` takes the password as an argument, so a
  `php -r` step loads FreshRSS's own CLI bootstrap and calls `FreshRSS_user_Controller::createUser` with the password from standard input.
  The database is in `data/`, which FreshRSS's own `.htaccess` denies to the web. The project publishes no checksum, so the SHA-256 was
  computed from the https download.
- Both are in the e2e catalogue run (`test/e2e/install/appcatalog.py`).

Left for later, each needing more than these two did:
- Matomo: no command line installer.
- Nextcloud, Moodle, PrestaShop and OpenCart: their CLI installers take the admin password as an argument, so they need an answers file
  or an in-process call like the two above.
- MyBB and Dolibarr: web installers only, so they need an answers file.
- Drupal: its CLI installer is meant for development.
- Kanboard: creates admin/admin, which must be changed in-process.

## Consequences

- The catalogue has eleven apps.
- The FreshRSS steps were run by hand with the test VM's PHP 8.3: the install worked, and the user was created with a password hash. The
  e2e run on the VM (TODO C) has not been done yet, and neither phpBB step has run anywhere so far.
