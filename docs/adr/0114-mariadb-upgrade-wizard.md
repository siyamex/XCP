# ADR-0114: MariaDB upgrade wizard

- Status: accepted
- Date: 2026-12-14
- Feature: ADM-DB-05 (version upgrade wizard, with a backup first)

## Context

MariaDB gets security and bug-fix releases, and sometimes a server moves to a newer series. Upgrading it by hand is easy to do
wrong: no backup, a missing `mariadb-upgrade`, a restart nobody warned the customers about. The panel's root agent can do the
steps in the right order and keep a dump that is checked.

## Decision

- **The panel goes as far as the server's package sources go.** It does not add or change apt sources, keys or pins, so it
  never takes a caller's package name, address or key: the agent installs exactly `mariadb-server` and `mariadb-client` with
  `--only-upgrade`. A move to another series (for example 10.11 to 11.4) is done by the admin pointing the server at the repository
  for that series (mariadb.org), after which the wizard shows the newer candidate and runs the same steps.
- **Three agent calls**: a plan (installed version, the version `apt-cache policy` offers, the size of the data folder, free
  space where dumps are kept, the dumps there), a backup, and the upgrade. The API runs backup and upgrade as one job
  (`mariadb.upgrade`, one attempt, never retried blindly; a lock key and `Unique` refuse a second one) and reports the steps.
- **The dump is the only way back, so it is checked.** `mariadb-dump --all-databases --single-transaction` (with routines, events,
  triggers, and the system tables, so the users and their grants) goes through gzip into a `.part` file in
  `/var/backups/xcp-mariadb-upgrade` (folder 0700, file 0600, root). It is read back: a valid gzip stream whose last lines are
  mysqldump's `-- Dump completed`. Only then is it renamed. There must be room for it (free space at least the size of the data plus
  256 MB) before it starts. The upgrade call takes the dump's name (the format is fixed), refuses one that is more than a day old or that fails the
  check again, so a package cannot be upgraded without a fresh good dump. The newest three dumps are kept (each holds all the data and every
  password hash, so they are not left to pile up); they are in no folder the backup or download features reach.
- **The upgrade**: `apt-get update`, `apt-get install --only-upgrade` (non-interactive, keeping config files) when the candidate differs
  from the installed package, start MariaDB if the package left it stopped, wait until it answers, then `mariadb-upgrade`.
  With nothing newer on offer the dump and `mariadb-upgrade` still run, which brings the system tables up to date after a
  package upgrade done by hand.
- **Meanwhile every other MariaDB call of the agent fails at once** with "being upgraded" (gRPC Unavailable), instead of waiting
  on a server that is restarting. Customers' sites lose their database connections while MariaDB restarts; the confirmation says so.
- **Admin only, typed confirmation** (`upgrade`), audited at the start and at the end (versions, dump name, step and error on a
  failure). Routes `GET`/`POST /api/v1/server/mysql/upgrade`; a card on the Databases page with the plan, the warning and the progress.

## Not done

Changing package sources or series from the panel; restoring from the dump (it is a plain `mysql < dump` by an admin, the path is shown);
Galera or replicas; PostgreSQL.

## Consequences

An upgrade is only as safe as its dump: the dump is verified, but a restore has not been rehearsed by the wizard. The package step is
covered by unit tests (the order, the refusals, the flags) and by the service test with the fake agent, and was not run against a
real newer package, because the test servers' sources offer nothing newer; what ran for real is the dump, its check, the
permissions, the pruning, `mariadb-upgrade` and the restart-free path, twice, on the VM and in the CI container.
