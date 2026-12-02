# ADR-0062: Importing cPanel backups

- Status: accepted
- Date: 2026-12-01
- Features: ADM-MIG-01 (import a cPanel backup), ADM-MIG-05 (review log)

## Context

Hosts moving to XCP bring accounts as cPanel backups:
`cpmove-<user>.tar.gz`, made by `pkgacct` or by the customer's "full
backup". A backup holds:

- The account's settings (`cp/<user>`) and its domains (`userdata/`).
- The home folder: a nested `homedir.tar`, or `homedir/` entries.
- A dump per database (`mysql/<db>.sql`), and the database users with
  their grants (`mysql.sql`).
- The mailboxes, in `homedir/etc/<domain>/{passwd,shadow,quota}`, with
  Maildirs in `homedir/mail/<domain>/<box>/`.
- The forwarders (`va/<domain>`) and the crontab (`cron/<user>`).

## Decision

- **The admin puts the file in `/var/backups/xcp-import/`** (scp, sftp).
  Uploading from the browser is ADM-MIG-06.
- **The admin inspects first.** The agent reads the archive and returns a
  manifest: the user, domains, databases, users and grants, mailboxes,
  forwarders, cron lines, and warnings about what will not come over. The
  panel shows it.
- **Importing is one job.** It runs as the admin who started it and
  records each step and every warning in an import record:
  1. The account is made with the chosen username, package and a new
     password. The cPanel login password does not come over.
  2. The domains are made: addon domains (with their document roots),
     subdomains, and parked domains as aliases.
  3. The databases and their users are made under the new prefix, with
     their grants. A user keeps its password: the MariaDB native hash
     (`*HEX`) is imported as it is.
  4. The mailboxes keep their passwords. Dovecot checks the
     `{SHA512-CRYPT}` (and other crypt) hashes cPanel stores, so the agent
     accepts those schemes besides `{ARGON2ID}`. A changed password gets
     XCP's own hash. Forwarders and cron jobs come over too.
  5. After the account's jobs have run, the agent unpacks the home as the
     account:
     - It skips cPanel's own folders: `etc/`, `.cpanel`, `tmp/`, `logs/`,
       `.trash/`, `ssl/` and the like.
     - It moves each mailbox's files into XCP's layout:
       `mail/<domain>/<box>/` becomes `mail/<domain>/<box>/Maildir/`.
       Dovecot's caches are dropped.
     - It removes XCP's placeholder pages.
  6. The agent loads each dump into its database as a temporary MariaDB
     user limited to that database, as restores do. `USE` and
     `CREATE DATABASE` lines are dropped, so a dump lands in the new name.
- **Renaming.** A username that is taken, or not valid in XCP, can be
  changed when importing. Database and user names with the old prefix get
  the new one. Others get the new prefix put in front, with a warning.

## Not imported (warned)

- DNS zones: XCP makes its own for the domains on this server.
- SSL certificates: AutoSSL issues new ones.
- Mail filters, autoresponders and the default (system) mailbox.
- PostgreSQL databases.
- FTP accounts.
- The cPanel password.

## Consequences

- An archive is read twice (inspect, then import) and the nested home tar
  once more. Big accounts take as long as their data.
- Crypt-hashed mail passwords stay until the customer changes them.
  Argon2id then takes over.
