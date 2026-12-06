# ADR-0068: The security advisor

- Status: accepted
- Date: 2026-12-06
- Feature: ADM-SEC-06 (security advisor: checks for weak settings with fix buttons)

## Context

A panel can say "off" while the server does something else: a file in
`sshd_config.d` that overrides what the panel set, a compiler whose
permissions a package upgrade reset. Admins also forget settings that were
never turned on. They want one page that says what is weak and fixes what
is safe to fix.

## Decision

- **The server is read, not the panel's memory.** One agent call,
  `SecurityState`, returns what runs: SSH's effective rules (`sshd -T`),
  who may execute the compilers (file permissions), Postfix's relay rules
  (`postconf`), whether root has an SSH key, and the installed PHP versions.
  A mismatch between the panel's stored SSH settings and what runs is a
  finding of its own (`ssh_drift`).
- **A check that cannot be made says "unknown", never "ok".** With the
  agent down, or `sshd -T` or `postconf` unable to answer, the checks that
  need them show "not checked", and the page does not turn green. A mail
  server that is not installed is a suggestion, not a failure.
- **sshd need not be running.** Ubuntu starts it on demand from
  `ssh.socket`, so on many servers `ssh.service` is idle. Its run folder
  `/run/sshd`, which only the running service has, is made before `sshd -t`
  and `sshd -T`, so they work on an idle server. A settings change reloads
  sshd with `try-reload-or-restart`: a running sshd reads it at once, an idle
  one when it starts.
- **The checks:**
  - SSH login as root with a password; SSH passwords; the drift above.
  - An open mail relay: `mynetworks` containing a `/0` network, or
    `smtpd_relay_restrictions` with a bare `permit` or nothing that refuses
    unknown destinations.
  - Compilers that any account can run.
  - PHP versions without security fixes, or within 60 days of it. The
    dates are in the code, from php.net's supported-versions and eol pages
    (read on 2026-12-06). A version the table does not know is "not
    checked".
  - Two-factor sign-in not required; admins without it (a passkey counts,
    as it does for the panel's own rule).
  - Password length under 12; no automatic OS updates; no process limit;
    firewall off; no backup schedule; the web application firewall off;
    malware scans off.
- **Fix buttons are for settings that are safe and can be changed back.**
  - A button sends only the id of a check. What it changes comes from a
    fixed table on the server and goes through the server settings, so it
    is validated, applied and audited like a change made by hand. The
    advisor adds its own `advisor.fix` audit entry, then checks again and
    returns the result.
  - A fix is offered only when the check says it is safe now:
    - Root login: only while root has an SSH key, so the fix cannot lock
      root out.
    - Requiring two-factor sign-in: only when every admin already has it.
  - No button: SSH passwords (switching them off also cuts off every
    customer who signs in over SSH with a password), PHP versions (removing
    one breaks sites), the open relay, the firewall, backups and malware
    scans. The check says what to do and
    links to the page.

## Consequences

- `smtpd_relay_restrictions` decides relaying; where it is empty (a
  configuration from before Postfix 2.10), `smtpd_recipient_restrictions`
  does, and the advisor reads that instead.
- The PHP date table must be kept up to date; its comment says where from.
- Not done: checks that need new agent probes (certificates close to
  expiry are in the alerts; weak TLS settings, world-writable files in
  homes, outdated panel version).
