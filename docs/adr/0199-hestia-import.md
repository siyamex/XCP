# ADR-0199: Import HestiaCP backups

- Status: accepted
- Date: 2026-12-27
- Feature: ADM-MIG-03 (P5), the HestiaCP part

## Context

ADR-0062 imports cPanel and DirectAdmin backups. HestiaCP (and VestaCP, its parent) is the other free panel people move away
from. Its backup is written by `v-backup-user`, and this design follows that script (HestiaCP main, read 2026-12-27).

The backup is `USER.DATE.tar`, an uncompressed tar of `./`, containing:

- `pam/passwd`;
- `hestia/user.conf`;
- per web domain, `web/<domain>/hestia/web.conf` and `domain_data.tar.zst` (or `.tar.gz`);
- per mail domain, `mail/<domain>/hestia/mail.conf` and `<domain>.conf` (the accounts), plus `accounts.tar.zst` (the Maildirs);
- per database, `db/<db>/hestia/db.conf` and `<db>.mysql.sql.zst`;
- `cron/cron.conf`;
- `user_dir/<item>.tar.zst`, one per remaining item of the home.

Hestia's records are `KEY='value'` lines.

## Decision

- The import folder accepts `.tar` as well as `.tar.gz`, `.tgz` and `.tar.zst`.
- A backup is Hestia's when its first real entry is one of these top folders, or the `.zstd` mark.
- Everything goes through the existing import job, which takes the manifest, then restores the home and the dumps by source.
- Sites keep Hestia's folders: every domain's document root is `web/<domain>/public_html`, so paths in the site's own settings
  (a WordPress `ABSPATH`, cron commands) still point to the right place when the user name is kept.
- The main domain is the first web domain in name order, because Hestia has no main domain. The others become addon domains.
  Aliases other than `www.` become alias domains.
- Mailboxes keep their passwords. The `{SHA512-CRYPT}` and `{BLF-CRYPT}` (bcrypt, Hestia's current default) prefixes are
  stripped, and the importer puts the scheme back.
- A mailbox's `ALIAS` becomes forwarders to it, and its `FWD` becomes a forwarder.
- The Maildirs (`<box>/cur`, as cPanel's) go to `mail/<domain>/<box>/Maildir`.
- Database users keep their native hash, with all privileges on their database.
- Cron jobs are decoded (`%quote%`, `%dots%`, `%spc%`). Suspended ones are left out.
- `logs/` and `stats/` of a site do not come over, and neither do `user_dir` items named like XCP's own folders.

## Not imported (each a warning)

- PostgreSQL databases.
- Catch-all addresses and autoresponders.
- A custom document root (the site uses `public_html` instead).
- DNS records: zones are made from this server's template.
- Forward-only: the forwarder is made, and the admin checks it.
- SSL certificates (AutoSSL issues new ones).
- Mail domains without a website get a warning too.

## Consequences

- VestaCP backups have the same layout under `vesta/`, so they are read the same way. That has not been tried with a real one.
- Plesk and CyberPanel are not covered yet. Plesk's backups are many XML-described volumes, often with encrypted secrets.
- Checked on the test server with a backup built in the layout above, using real tar, gzip, `openssl passwd -6` and a native
  database hash:
  - the site ran as the account and read its imported database with the old database password;
  - the alias and `www.` names served it;
  - the old mail password opened the imported message over IMAP;
  - `logs/` stayed out and the `user_dir` files came over.
- A backup made by a real Hestia server has not been imported. The paths come from Hestia's script, not from a sample.
