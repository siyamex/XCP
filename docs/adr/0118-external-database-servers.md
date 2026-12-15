# ADR-0118: External MariaDB servers

- Status: accepted
- Date: 2026-12-15
- Feature: ADM-DB-06 (use an external DB server for new accounts)

## Context

A larger hosting setup wants the customers' databases on a server of its own (or a managed one), away from the web server. XCP's agent
reached one MariaDB: this server's, over a socket, as root.

## Decision

- **Per account, chosen when the account is made.** The admin keeps a list of external servers and may pick one as the default for new
  accounts (or this server's own again). An account records the server it was made on (`accounts.db_server_id`, empty is this server) and keeps it.
  Accounts that exist stay where they are; moving databases between servers is not offered. A server cannot be removed while an account is on it.
- **The agent connects over the network** with the admin account the panel gives, always over TLS: the certificate is verified (the system's
  authorities, or the profile's CA), there is no switch that skips it, and TLS 1.2 is the least. The profiles reach the agent through
  `MySQLServersApply` and are kept in `/etc/xcp/secrets/db-servers.json`, root-only; the API stores the password sealed with the master key,
  never returns it and never writes it to the audit log, and offers the profiles to the agent again when it starts. Adding or changing a server
  tests it first and refuses one whose admin account lacks `ALL PRIVILEGES ON *.* WITH GRANT OPTION`.
- **The server is named in the context of a call** (`agent.WithMySQLServer`), carried over the RPC as `mysql_server` on the account-level
  requests only (apply, remove, sizes, drop, rename, maintain, export, import, sign-on, backup, restore of databases, import restore). The server's own
  settings (tuning, processes, upgrade, listening, root password, inventory) never take one: they are about this server's MariaDB. So the account-level code
  did not change shape, and a forgotten call site means "this server" rather than a wrong one.
- **Locks are per server**: a call on an external server holds that server's lock only, so a slow or dead one stalls nothing else, and
  this server's calls neither wait for it nor are refused while its MariaDB is being upgraded.
- **The users are made for the client host** (`client_host` of the profile, an IP address or a network, never `%`): this server as the
  database server sees it, which only the admin can know behind a NAT. The accounts' remote hosts (USR-DB-05) are added to it as before.
- **Dumps and restores use the command line programs over the network**: the password in `MYSQL_PWD` (not the arguments), `--ssl
  --ssl-verify-server-cert`, and a temporary file for the CA that is removed after. A restore makes its temporary user for the client host.
- **What applications are told**: the overview of the databases gives the external host, the port and the server's name; the wizard gives the
  port; phpMyAdmin is off for these accounts (its sign-on is a local ticket), and the API refuses a sign-on with a message that says why.

## Not done

Moving an account's databases between servers; the database map's orphan search and drop on external servers (they look at this server only); phpMyAdmin
for external databases; PostgreSQL; a restore of a terminated account's backup puts its databases on this server (the new account row is
made by the restore, not by the default); the server's own monitoring (processes, slow log) of an external server.

## Consequences

The feature was tried against a second MariaDB on the same machine (port 3307, TLS required, its own certificate and certificate authority),
not against a managed service or another host: the NAT question (which address the database server sees) is the admin's to answer and has not been
tried. A firewall between the servers is the admin's.
