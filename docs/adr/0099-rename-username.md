# ADR-0099: Renaming an account's username

- Status: accepted
- Date: 2026-12-08
- Feature: ADM-ACC-07 (rename username: moves home, mail paths, cron, quotas)

## Context

The username is the name of the Linux user, its group and home folder, the web
server's and PHP's files for the account, its systemd slice, its cron, Redis and app
units, its backup folder and the names of its backup files. An admin or reseller who
made a typo, or whose customer changed name, had to terminate the account and start
again.

## Decision

- **`POST /accounts/{id}/rename`** (admins and resellers who may modify the
  account; not customers). The new name follows the username rules and must not be
  an account's or a login's. The account must be active or suspended.
- **Remove under the old name, make again under the new one**, as one job under the
  account's lock: the websites (virtual hosts, PHP pool) and what mail, FTP, cron, Redis
  and apps keep on the server under the old name are removed the way termination
  does (the data in the home stays); the agent stops the user's processes and runs
  `usermod --login --home --move-home` and `groupmod --new-name` (same user and group
  ID, so files, quotas and limits stay as they are) and renames the malware quarantine
  folder; the backups are moved under the new name; then one database transaction
  gives the account, its login and its backup rows the new name and queues the normal
  account apply, which makes everything again from the database. The account's
  services are off while that runs, a few minutes.
- **Repeatable**: every step can be done again (the agent answers "already renamed";
  removals of what is not there succeed), so a failed job retries safely.
- **Refused for an account with databases or database users** (409
  `has_databases`): the names of MariaDB and PostgreSQL databases and users start with
  the username, the servers cannot rename a database in place, and the agent
  refuses a database whose name does not start with the owner's. The customer's
  databases would have to be copied and dropped: not done.
- **Backups follow the name**: the folder and the files (`<user>-<time>.tar.zst`),
  and the rows; an incremental backup's parent (ADR-0098) is found under the
  account's current name; the put-together copies are dropped. Copies at remote
  destinations keep the old name (they are not touched).
- **Not changed**: paths inside the account's own files that name `/home/<old>/`
  (a `wp-config.php`, a script), imports' and transfers' history, and the mail
  folders' index files (Dovecot rebuilds what it must; a client may resynchronise).

## Consequences

- The customer signs in with the new name from then on; sessions stay.
- The old name is free for another account at once.
- Not done: renaming databases with the account, renaming while the account is being
  created or terminated, and a rename of a reseller or an admin login (a different
  thing).
