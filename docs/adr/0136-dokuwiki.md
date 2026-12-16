# ADR-0136: DokuWiki

- Status: accepted
- Date: 2026-12-16
- Feature: USR-APP-01, after ADR-0135

DokuWiki 2026-07-14d (PHP 8.2, no database) is added as a recipe: the project's GitHub `.tgz`, SHA-256 computed from the download. DokuWiki has no
command-line installer, so the recipe does what its web installer does: `conf/local.php` (title, ACL on, `@admin` is the superuser, self-registration
off), `conf/acl.auth.php` (everyone reads, signed-in users edit), and `conf/users.auth.php` with a **bcrypt hash made in PHP from the password on
standard input** (the password is never on a command line or in a file; `umask(077)`), then `install.php` is deleted so the installer cannot be
run later. Input patterns keep quotes and newlines out of the values placed in the PHP and in the config.

Verified on the VM by `appcatalog.py`: installed by a customer, the front page shows the wiki title, the users file has `boss:$2y$...` and not the
password, `install.php` is gone, uninstall empties the folder. **Not verified: signing in as the administrator in a browser** (only the hash's presence),
other PHP versions, a node, the CI container. Update is not offered (a new release is a new recipe version after review).

## Tried and left out: phpBB

phpBB 3.3.20 was tried (its own CLI installer, a 0600 YAML file holding the passwords, deleted afterwards). **download.phpbb.com answers 403 to every
client that does not call itself curl**, including a plain "XCP app installer" and a browser-like name. The installer will not pretend to be another
program to get past a vendor's block, so phpBB is not in the catalogue. (The three small engine additions made for it were taken out again.) The
password check of this recipe also showed the e2e admin password needs no spaces; `appcatalog.py` now uses one without.
