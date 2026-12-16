# ADR-0124: Moving an account's databases between database servers

- Status: accepted
- Date: 2026-12-16
- Feature: ADM-DB-06 follow-up (ADR-0118 left this out)

## Decision

`POST /accounts/{id}/db-server` with `db_server_id` ("" is this server's own MariaDB) queues one job (`account.dbmove`; admin only; the account's lock;
unique per account; one attempt). It makes a databases-only backup (the same code as an ordinary backup) on the server the databases are on, checks it
(`BackupInspect`), switches `accounts.db_server_id` in a transaction, makes the databases and their users on the new server with the ordinary apply
(`databases` apply, using the account's own stored users and grants), loads the dump into them, records `account.dbmove`, and last drops the account's
MariaDB databases and users from the old server (`MySQLAccountRemove` for that server only: PostgreSQL databases are untouched). The temporary dump is
removed in every case. A failure after the switch switches back and drops what was made on the new server; the old one is untouched until the end. A
failed drop on the old server does not fail the move: it is reported in the job and its result (`cleanup_error`).

Refused with 409: an account on a node (its databases are on the node's own server), the server it uses already (`same_server`), an unknown server
(`no_such_server`), an account not active or suspended, and anything else running on the account (`busy`). With this an account on an external server
can be brought to this server and then moved to a node (ADR-0120).

## Limits

The account keeps using the old server while the dump is made and loaded: changes made after the dump are lost. Users' passwords are carried by the
panel's stored credentials, not the dump; grants and remote hosts follow the account's rows. Tested with the fake agent (calls, switch, rollback,
refusals); **not tried against a real second MariaDB server**.
