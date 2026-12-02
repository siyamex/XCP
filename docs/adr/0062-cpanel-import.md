# ADR-0062: Importing cPanel and DirectAdmin backups

- Status: accepted
- Date: 2026-12-01
- Features: ADM-MIG-01 (import a cPanel backup), ADM-MIG-02 (import a
  DirectAdmin backup), ADM-MIG-05 (review log)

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

- **The admin puts the file in `/var/backups/xcp-import/`**, by any of
  three ways (the last two are ADM-MIG-06):
  - scp or sftp.
  - Uploading it in the panel.
  - Having the server download it from an address.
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

## DirectAdmin

A DirectAdmin backup is `user.<reseller>.<user>.tar.gz` (or `.tar.zst`). It
has no top folder, which is how the agent tells it from a cPanel backup.
The parts are:

- `backup/user.conf`: the user, main domain, email and package.
- Per domain, under `backup/<domain>/`:
  - `domain.conf`, `subdomain.list` and `domain.pointers`.
  - `email/passwd`, `email/quota` and `email/aliases`.
  - The Maildirs under `email/data/imap/<box>/Maildir`.
- `backup/<db>.sql` (or `.sql.gz`), each next to a `<db>.conf` that holds
  its users: the MariaDB hash and the privilege columns.
- `backup/crontab.conf`.
- `domains/<domain>/` with the sites, and `backup/home.tar.gz` with the
  rest of the home.

How it comes over:

- The import keeps DirectAdmin's layout: each domain's folder stays
  `domains/<domain>/public_html`, including the main domain's, whose
  document root is changed to it.
- Subdomains are `public_html/<sub>`.
- Pointers become aliases. A pointer that redirected is warned about.
- Logs and stats, and DirectAdmin's own `imap/` copy in the home, stay out.

This part follows DirectAdmin's documented backup layout. It is tested
with archives built that way, not yet with one made by DirectAdmin
itself.

## Getting a backup to the server (ADM-MIG-06)

- **Uploads come in chunks of at most 8 MB.** A chunk is accepted only at
  the offset the upload has reached. Otherwise the answer says where it
  is, so a broken upload goes on from there.
  - The agent writes the chunks to `.upload-<id>` in the import folder.
    The folder is root's, and the API cannot write there.
  - Finishing names the upload with a hard link, never over an existing
    file.
- **A download from an http(s) address** is a job. The agent writes to
  `.fetch-<random>`, then names it the same way.
  - Admins only. The address may hold a token: the audit records only its
    host.
- **Limits.** A backup is at most 200 GB. Partial files are hidden from
  the list and removed after a day.

## Unpacking under the account's lock

The home and the dumps are unpacked by a second job under the account's
lock. A site job queued late, by something else the import set off, cannot
then run during the unpack. If one did, it would make a document root
that did not exist yet, with a placeholder page that hides the site's own
index.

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
