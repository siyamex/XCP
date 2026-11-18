# ADR-0042: The web terminal runs the account's login shell in its own socket-activated helper

- Status: accepted
- Date: 2026-11-18
- Feature: USR-ADV-03 (web terminal); builds on ADR-0009 (xcp-userd), ADR-0040 (SSH keys) and ADR-0041 (jailed shell)

## Context

Customers with shell access want a shell without an SSH client. The plan
put the terminal's pseudo terminal in xcp-userd (01-architecture), but the
file helper's unit is locked down for file work: no network, no namespaces,
no writable-and-executable memory, a system-call filter. A shell there could
not run `git clone`, `composer` or Node, and could not start the jail of
ADR-0041, which needs user namespaces.

## Decision

- **Its own units:** xcp-install adds `xcp-term@.socket` and
  `xcp-term@.service`. The socket is `/run/xcp-userd/<user>.term`, in the
  folder only root and the `xcp` group can enter (ADR-0009), so the account
  itself cannot connect. The service runs `xcp-userd --terminal` as the
  account's user in the account's slice (its CPU, memory and task limits
  apply), with no capabilities and `NoNewPrivileges`, and nothing else
  restricted: the shell is the one SSH gives.
- **The login shell from /etc/passwd**, read again for every terminal, run
  as a login shell (`-bash`, `-xcp-jailsh`) in the home folder on a pseudo
  terminal with a small environment (HOME, USER, SHELL, PATH, TERM, LANG). A
  jailed account gets `xcp-jailsh`, so the web terminal is jailed exactly as
  SSH is. nologin or false: refused (`no_shell`).
- **The agent only starts the socket** (`UserHelperStart` with
  `terminal`), the first time and after a reboot; suspension and removal
  stop both helpers, which ends open terminals.
- **xcp-api checks, the helper runs.** `GET /accounts/{id}/terminal` is a
  WebSocket: admins for admin-owned accounts, customers for their own when
  the package has the `ssh` feature and a shell, the account active. Only a
  signed-in browser (no API tokens) from the panel's own pages (Origin and
  Sec-Fetch-Site). xcp-api opens a WebSocket to the helper over the socket
  and passes messages between the two.
- **One protocol on both hops:** binary messages are the terminal's bytes;
  text messages are JSON, `resize` towards the shell and `exit` back. From
  the browser only binary messages and valid resizes (at most 500 x 300)
  pass; anything else closes the terminal (1008).
- **Bounds:** at most 3 terminals per account (the helper counts); closed
  after 30 minutes without input (4000); every minute the session and the
  account's access are checked again, and a sign-out, a revoked session,
  a package without a shell or a suspension closes it (4001).
- **Hanging up:** when the browser goes, the helper sends SIGHUP to every
  process of the shell's session (bash does not always pass it on to its
  jobs when the terminal goes at the same time) and kills what is left two
  seconds later. Programs that left the session stop when the helper exits,
  10 minutes after the last terminal closed. Long work belongs in cron jobs.
- **Audit:** `terminal.open` and `terminal.close` (how it ended, how many
  seconds), with the impersonator when someone helps a customer. Keystrokes
  and output are not recorded.
- **Browser:** xterm.js, loaded only when a terminal is opened. Its
  `<style>` elements get the page's CSP nonce, as the code editor's do; no
  `unsafe-inline` is needed.
- **Jail touches (ADR-0041):** inside the jail Ubuntu's daily motd is
  skipped (`MOTD_SHOWN`) and `/etc/apt` and the command-not-found data are
  bound read-only, so a jailed login prints no warnings.

## Consequences

- A shell in the browser has the same rights as one over SSH: the account's
  user, its limits, its jail. The panel adds no root path.
- A compromised xcp-api can open a shell as any account; it could already
  change their files through the file helper.
- The admin's root terminal (ADM-SRV-10) is not part of this: it needs a
  root process, which the privilege split keeps out of xcp-api.
- Background programs do not outlive the terminals for long; `nohup` is no
  way around it.
