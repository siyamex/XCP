# ADR-0186: Drupal in the app installer

- Status: accepted
- Date: 2026-12-23
- Feature: TODO-whmcs-parity B2

## Context

ADR-0175 left Drupal out: its own command line installer (`core/scripts/drupal install`) is for development, with SQLite and PHP's web
server. Drush, which hosts use, is a Composer tool that the release does not carry.

## Decision

- **Drupal 11.5.1** (MySQL, admin at `/user/login`), the newest release for PHP 8.3; Drupal 12 needs a newer PHP than Ubuntu 24.04 has.
  The tarball carries `vendor/`. drupal.org publishes only an MD5. It matched the download, and the recipe pins the SHA-256 of that
  https download.
- One `php -r` step does what Drush's `site:install` does. It copies `default.settings.php` to `settings.php` and calls
  `install_drupal()` without a browser, with the installer's form values: the MySQL driver by its namespace, the standard profile, English.
  The passwords come from standard input, so no command line shows them.
- A second step:
  - sets `settings.php` to 0400;
  - adds `trusted_host_patterns` for the domain (and `www.`);
  - changes `Options -Indexes -ExecCGI -Includes -MultiViews` to `Options -Indexes -MultiViews` in the `.htaccess` files Drupal wrote
    under `sites/default/files`, because our vhosts do not let a `.htaccess` change ExecCGI or Includes. Drupal never overwrites an
    existing `.htaccess`.
- **Removing an install first lets the account write in its own folders.** Drupal leaves `sites/default` at 0555, which kept the uninstall
  from deleting it. `ClearFolder` now runs `find -type d ! -perm -u+w -exec chmod u+w` as the account before `find -delete`. find does not
  follow symbolic links. This applies to every app; WordPress and Backdrop were removed again by the e2e run to check it.
- In the e2e catalogue run.

## Consequences

- The catalogue has eighteen apps.
- Drupal 11.5's standard profile sets the front page to `/admin/welcome`, which visitors see as "Access denied" until the site owner sets a
  front page. That is Drupal's choice, the same from its web installer.
- The Twig cache folders that Drupal makes later, at its first page views, get its original `.htaccess`. Apache answers a request for them
  with an error instead of 403; nothing is served from them either way.
- Still left: Matomo, MyBB and Dolibarr (web installers only), Moodle (a data folder outside the web root, and its own cron), PrestaShop (a
  zip inside a zip).
