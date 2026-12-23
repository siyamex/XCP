# ADR-0185: Concrete CMS in the app installer

- Status: accepted
- Date: 2026-12-23
- Feature: TODO-whmcs-parity B2

## Context

ADR-0181 left Concrete CMS for later. Its release zip (about 77 MB) carries `vendor/` and a console installer, `c5:install`, which takes
both passwords as options.

## Decision

- **Concrete CMS 9.5.8** (MySQL, admin at `/index.php/login`, user `admin`). The zip has no published checksum; its SHA-256 was computed
  from the https download.
- One `php -r` step reads both passwords from standard input and runs `concrete/bin/concrete c5:install` in the same process with them in
  `$_SERVER["argv"]`, so no command line shows them. The console's exit code is the step's.
  - `--disable-marketplace-connect`: the install makes no call out.
  - `--no-interaction --ignore-warnings`: optional checks only warn, as on Concrete's web installer, where they can be passed. On the
    test server the database and PHP time zones differ, and without the flag that warning stopped the install. Required checks still
    stop it.
- A second step sets `application/config/database.php`, which holds the database password, to 0600.
- The site name may not contain `&` or `'`. Concrete stores the name HTML-escaped and escapes it again on its pages, so those characters
  showed as entities. The name can be changed in Concrete's dashboard afterwards.
- In the e2e catalogue run.

## Consequences

- The catalogue has seventeen apps.
- Still left: Matomo, MyBB and Dolibarr (web installers only), Drupal (its console installer is for development), Moodle (a data folder
  outside the web root, and its own cron), PrestaShop (a zip inside a zip).
