# ADR-0200: Import CyberPanel backups

- Status: accepted
- Date: 2026-12-27
- Feature: ADM-MIG-03 (P5), the CyberPanel part

## Context

CyberPanel's site backup is written by `plogical/backupUtilities.py` (the `stable` branch, read 2026-12-27). It is
`backup-<domain>-<date>.tar.gz`, a gzip tar of `./` containing:

- `meta.xml`, which holds:
  - the master domain and its system user (`externalApp`);
  - the child domains with their paths;
  - the databases, with their users and native hashes;
  - aliases;
  - DNS records;
  - mailboxes with `{CRYPT}` + bcrypt hashes;
- `public_html/`, an rsync of the whole `/home/<domain>/` (without `logs`, the backup folders and `lscache`);
- `vmail/<box>/Maildir`, the master domain's mail;
- `<db>.sql` or `<db>.sql.gz`.

Older versions put the document root in `public_html.tar.gz`.

## Decision

- A backup is CyberPanel's when its first real entry is a file at the top, or its `public_html` or `vmail` folder. cPanel's
  have a top folder; DirectAdmin's start in `backup/` or `domains/`; Hestia's are recognised first.
- The account is the site's system user, and its main domain the master domain.
- The old `/home/<domain>/` becomes the account's home, so `public_html` stays the main document root.
- Child domains keep their paths below it. A subdomain of the master domain becomes a subdomain; any other child becomes an
  addon domain. A child served from outside the home gets `public_html/<name>`, with a warning.
- Aliases become alias domains.
- Mailboxes keep their passwords: the `{CRYPT}` prefix goes, and the importer adds `{BLF-CRYPT}` or the scheme of an older
  `$6$` hash.
- The master domain's Maildirs go to `mail/<domain>/<box>/Maildir`.
- Database users at `localhost` keep their hash, with all privileges on their database. Users at other hosts are left out.
- A database without a dump in the backup is left out, with a warning.
- The old `public_html.tar.gz` form is unpacked into `public_html`.

## Consequences

- CyberPanel names databases after the domain (`exam_db`), not the user. The importer gives them and their users the account's
  prefix (`user_exam_db`), as for any unprefixed name. The site's own settings (`wp-config.php` and the like) then name the old
  database, so the inspect says to change them. On the test server the site read its data once its settings had the new
  names.
- Not imported, each with a warning:
  - the mail of child domains (CyberPanel's backup holds only the master domain's, though its mailboxes are made);
  - DNS records: zones come from this server's template.
- Not imported, and not mentioned: cron jobs, which the backup does not hold, and SSL certificates (AutoSSL issues new ones).
- Checked on the test server with a backup built in the layout above: real `tar`, a bcrypt mail hash from `htpasswd -B` and a
  native database hash. The results:
  - the subdomain and the alias served;
  - IMAP accepted the old mail password and showed the message;
  - the database user signed in with its old password and saw the dump's data;
  - `logs/` stayed out.
- A backup made by a real CyberPanel server has not been imported.
