# ADR-0244: Database dumps run as the account, never as root

- Status: accepted
- Date: 2026-12-29
- Feature: security fix for USR-DB-07, USR-BAK-02, ADM-MIG-01 to 03, ADR-0058 and ADR-0180

## Context

The agent ran `mariadb` and `psql` as root and piped the customer's dump into them. The dump's SQL ran as a
temporary database user with rights on one database only. But the clients do more than send SQL. Confirmed on
the test server with MariaDB 10.11.14:

- `\! command` in a dump ran the command as root. `psql` has the same command.
- `LOAD DATA LOCAL INFILE '/etc/shadow'` loaded a root-only file into the customer's own table. The client's
  `--sandbox` option does not stop this.
- `edit` started an editor as root. `--sandbox` does not stop this either.

Any customer who could import a dump could become root. So could the author of a backup from another panel that
an admin imported.

## Decision

- **The client runs as the account**, for every dump: import, restore, the four importers and app clones. All of
  them go through `runDump` (MariaDB) or `PostgreSQL.RestoreDump`. What a dump manages to run has the rights the
  customer already has through PHP and cron.
  - It runs in the account's slice, with `systemd-run --scope` and then `setpriv --reuid --regid --init-groups
    --no-new-privs`.
  - Not `systemd-run --uid`: in a scope it keeps root's supplementary group.
  - Not a transient service: the temporary password would be in the unit's environment or on a command line,
    which other accounts can read. A scope inherits the environment.
- **For MariaDB also** `--sandbox` and `--skip-local-infile`, so a dump cannot run commands or read files at
  all. A client that does not know `--sandbox` refuses to start, so imports fail closed there. The option exists
  from 10.5.25, 10.6.18, 10.11.8 and 11.4.2, which the supported distributions have in their updates.
- The clients get no option file from the account's home (`HOME=/nonexistent`) and `/bin/false` as the editor.
- The CA file for an external database server is now world-readable while a command runs. A CA certificate is
  not a secret.

## Consequences

- `psql` still runs `\!`, as the account. PostgreSQL's `\restrict` would block it, but current `pg_dump` writes
  that line itself and older versions do not know it.
- An import counts against the account's CPU, memory and process limits.
- `TestHostileDump` runs these attacks with the real client. It needs root and `XCP_TEST_ACCOUNT` on a test
  server, so CI skips it. `databases.py` has the same attacks through the panel.
