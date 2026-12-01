# ADR-0058: PostgreSQL databases next to MariaDB

- Status: accepted
- Date: 2026-12-01
- Features: ADM-DB-07 (PostgreSQL server on and settings), USR-DB-08
  (PostgreSQL databases and users)

## Context

Some applications want PostgreSQL. Customers expect the same flow as for
MariaDB: databases and users named after the account, a grant of a user on a
database, a wizard. MariaDB grants are per database; PostgreSQL's are per
object, and a table belongs to the role that made it, so two users of one
database cannot share tables without more help.

## Decision

- **Opt in.** xcp-install installs PostgreSQL switched off (Ubuntu's
  package, the main cluster). The admin turns it on in Settings → Databases.
  On, XCP writes:
  - `pg_hba.conf`: `postgres` by peer on the socket, everyone else by
    SCRAM on the socket and on 127.0.0.1 and ::1. Nothing remote.
  - `conf.d/90-xcp.conf`: `listen_addresses = 'localhost'` and
    `password_encryption = 'scram-sha-256'`.

  Ubuntu's own `pg_hba.conf` is kept as `pg_hba.conf.xcp-orig`. Off stops
  and disables the service; the data stays.
- **Same tables.** `databases` and `db_users` already had an `engine`
  column; it now takes `pgsql` too. A grant joins a user and a database of
  the same engine. The package's database and user limits count both
  engines together. Names are the same `<username>_<name>`; account
  usernames have no `_`, so the prefix is the account's.
- **One owner role per database.** Database `d` belongs to a NOLOGIN role
  `xcp:d`. "ALL" makes the user a member of `xcp:d` and sets
  `ALTER ROLE u IN DATABASE d SET role = 'xcp:d'`. In `d` the user then
  works as the owner role, so whatever any of the database's users makes
  belongs to the database, and every ALL user can use it.
- **Read-only.** The other grant is `SELECT`: CONNECT, USAGE on `public`,
  SELECT on its tables and sequences, and default privileges for what the
  owner role makes later. Other schemas are not covered.
- **Nobody else.** CONNECT is revoked from PUBLIC on every database.
- **Passwords.** The panel keeps a SCRAM-SHA-256 verifier, encrypted like
  the MariaDB hashes. The agent sets it as the role's password. PostgreSQL
  takes a verifier as it is, so no plain password reaches the agent.
- **The agent runs psql as postgres** (`runuser`), with SQL on standard
  input and `ON_ERROR_STOP`. This avoids a new driver dependency. Names are
  checked (`[a-z0-9_]`, with the account's prefix) and quoted. The
  verifier is checked against its format before it goes into a literal.
- **Suspended accounts** get NOLOGIN users. Terminating an account drops
  its databases (WITH FORCE) and its roles.
- **No takeover.** Terminating an account while PostgreSQL is off cannot
  drop its databases. A later account of the same name must not inherit
  them. Each database is marked (`COMMENT ON DATABASE`) with the panel's
  ID when made. An apply refuses a database of the same name with another
  mark: the admin must drop it. Users also lose any membership and CONNECT
  on databases of the account that the panel does not list.

## Backups

Account backups hold each PostgreSQL database as `pgsql/<name>.sql`, a
plain `pg_dump` without owners or grants and with `--clean --if-exists`.
Listings and restore lists name them `pgsql:<name>`. A restore runs the
dump as a temporary login role that is a member of the database's owner
role only and works as it in the database, over 127.0.0.1 with a password.
A crafted dump can reach nothing else, and what it makes belongs to the
database. The role is dropped afterwards.

## Not done yet

- Dump export and import from the databases page.
- A web admin with sign-on (Adminer).
- Server tuning settings.
- Remote access.

MariaDB's maintenance, export and import, and phpMyAdmin skip PostgreSQL
databases. The panel says so instead of offering them.

## Consequences

- Objects a user makes outside `public` while working as itself are its
  own. Removing the user drops them (`DROP OWNED`).
- Renaming a database renames its owner role. The apply that follows
  resets each user's role setting.
