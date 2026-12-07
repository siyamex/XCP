# ADR-0077: MariaDB process list, kill, and the slow query log

- Status: accepted
- Date: 2026-12-07
- Feature: ADM-DB-03 (process list and kill query; slow-query log viewer)

## Context

When the database server is slow it is usually one site: a plugin's query that
reads a million rows, a loop that opens connections. The admin had to open a
root shell to run `SHOW PROCESSLIST`, find the user, kill the query and work out
whose it was. The slow query log could be switched on (ADM-DB-01) but not read
in the panel.

## Decision

Three admin-only calls through the agent, which already has root's socket
connection to MariaDB:

- **Process list**: `information_schema.PROCESSLIST` without the panel's own
  connection, the longest running first, at most 500, statements cut at 2000
  characters. The panel adds the account of each database user: the name before
  the first underscore, which is how XCP names every database user (the same
  rule as the database server map).
- **Kill**: `KILL QUERY <id>` (the statement ends, the connection stays) or
  `KILL <id>`. The id is an integer and is formatted into the statement, never
  taken as text. **The user of the connection is read first and the server's own
  are refused** (`root`, `system user`, `event_scheduler`, `mariadb.sys`, `mysql`,
  `replication` and the like), so a guessed number cannot stop replication or
  the panel. A connection that is gone is a clear error, not a success. Each
  kill is audited with the connection's user and account, so the account's
  owner's audit trail shows it.
- **Slow query log**: on or off, the limit and file from MariaDB's own
  variables, and the newest 100 entries parsed from the last megabyte of the
  file (user, host, schema, query and lock time, rows sent and read, the time
  from `SET timestamp`, the statement). Entries are read-only data: nothing in
  them is run or put into a shell. Where the log is off it says how to turn it
  on (the MariaDB settings, ADM-DB-01); the panel does not change settings here.
- The page shows both in Databases → MariaDB connections and slow queries,
  refreshes the list every ten seconds, and asks before ending anything.

## Consequences

- A long kill list is one call each; there is no "kill all of an account"
  (it would need to be sure of the account's name rule when a user is of no
  account). The account's other connections are in the same table.
- The slow log's file path is MariaDB's own setting, changeable by root only.
- Not done: `EXPLAIN` of a slow query, `log_output=TABLE`, digest tables
  (performance_schema), per-account limits on connections (MAX_USER_CONNECTIONS
  is already set by the package).
