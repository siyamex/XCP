# ADR-0266: Internal services are closed to hosting accounts

Status: accepted (2026-12-31)

## Context

Everyone on a server shares its loopback address. Redis and Rspamd's
controller listened there without a password, so any hosting account could
read the mail history of the whole server and change the filter's data.

## Decision

- `xcp-isolation.service` loads a table of its own in nftables,
  `inet xcp_isolation`. Accounts (UID 10000 to 59999, and the users inside
  their containers) are refused on the ports of Redis, Rspamd, Mailman,
  Radicale, the DNS servers' control ports and the panel's own. It does not
  depend on the firewall being on, and nodes have it too.
- The web server's user is refused as well, except on the three ports it
  forwards for the panel: a `[P]` rule in a customer's `.htaccess` makes
  Apache ask for them.
- Redis needs a password, made once in `/etc/xcp/secrets/redis-password`. It
  comes from an extra file named in a systemd drop-in, so the package's own
  configuration is not edited.
- Rspamd's controller listens on `/run/rspamd/xcp-controller.sock`, for
  Rspamd and root only. By hand: `rspamc -h /run/rspamd/xcp-controller.sock stat`.
- `xcpctl doctor` fails when the table is missing.

## Consequences

- MariaDB, PostgreSQL, the web server and port 25 stay open to accounts:
  websites use them. Forged senders and unlimited local mail through port 25
  are a separate problem (XA-03).
- A program outside XCP that used the shared Redis without a password, or
  Rspamd's web page on port 11334, stops working.
- A command that flushes all nftables rules also removes this table until the
  unit or the server restarts; the password and the socket remain.
- A new internal listener must be added to the list in
  `internal/install/isolation.go`.
