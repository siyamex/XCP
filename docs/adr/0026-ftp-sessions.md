# ADR-0026: FTP sessions

- Status: accepted
- Date: 2026-11-04

## Decision

- The agent lists connections with `pure-ftpwho -s -n` (one line per session:
  pid, login, seconds, state, file, peer, ..., progress, bandwidth) and
  ends one with SIGTERM. Both are typed agent ops; the runner's allow-list
  has `pure-ftpwho`.
- The panel shows an account only the sessions whose login is one of its own
  FTP logins (`name@domain`), whatever else is connected.
- Ending a session takes a pid from the browser. The panel looks the pid up
  among the account's own sessions, and the agent looks it up again in a
  fresh listing for that same login, so a pid can never name another
  process or another account's session. Anything else is "not found".
- Ending is audited (`ftp.session.end`: login and client address). Only
  accounts that may change their FTP settings (not suspended) can end sessions.

## Not done

Admin view of all sessions, limits on simultaneous connections per login,
kicking by address.

## Addendum (2026-12-22, TODO D14)

On a server where nobody had connected over FTP yet, the customer's FTP page failed with a server error: Pure-FTPd makes its scoreboard
folder (`/var/run/pure-ftpd`) with the first connection, and `pure-ftpwho` exits with code 255 until then. The agent now answers "no
sessions" when that folder doesn't exist, without running `pure-ftpwho`.
