# ADR-0184: OpenCart in the app installer

- Status: accepted
- Date: 2026-12-23
- Feature: TODO-whmcs-parity B2

## Context

OpenCart is the online shop most often asked for after WooCommerce. ADR-0181 left it for later. Its release zip holds the whole source
tree with the site in `upload/`; its command line installer takes both passwords as options, prints `ERROR` and still exits 0; and it keeps
`system/storage` (logs, sessions, downloads) and `install/` in the web folder.

## Decision

- **OpenCart 4.1.0.4** (MySQL, admin at `/admin/`). The zip has no published checksum; its SHA-256 was computed from the https download.
- The first step moves `upload/` up and removes the rest of the tree. The install folder always starts empty, so nothing of the
  customer's is touched.
- The second step makes `config.php` and `admin/config.php` from the `-dist` files (0600: they get the database password). It reads both
  passwords from standard input and runs `install/cli_install.php` in the same process with them in `$_SERVER["argv"]`, so no command line
  shows them. The step fails unless the output says `SUCCESS`.
- The last step removes `install/` and writes `Require all denied` to `system/storage/.htaccess`.
- **Secret inputs may set `max`** (10 to 200): OpenCart refuses passwords over 20 characters, so the panel refuses them first (400 on the
  field) and the form stops at that length. The generated password is 20 characters.
- In the e2e catalogue run.

## Consequences

- The catalogue has sixteen apps.
- OpenCart's admin still offers to move `system/storage` out of the web folder. It is closed already. If the customer moves it, removing
  the install leaves the moved folder behind.
- `openssl` and `zlib` are not in `php_ext`: Ubuntu's PHP has them built in and the extension list does not show them.
- Still left: Matomo, MyBB and Dolibarr (web installers only), Drupal, Moodle, PrestaShop, Concrete CMS.
