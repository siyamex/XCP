# ADR-0111: Calendars and contacts (CalDAV and CardDAV)

- Status: accepted
- Date: 2026-12-14
- Feature: USR-MAIL-13 (calendars and contacts over CalDAV/CardDAV, via Radicale)

## Context

A mailbox owner wants calendars and an address book that sync with phones and computers, next to the mail. Writing
CalDAV and CardDAV is a large task, and Radicale does it well: small, file-based, no database.

## Decision

- **Radicale 3 stores them**, installed with the mail role (`radicale` from the distribution), listening on
  `127.0.0.1:5232` only, with its web interface off, one folder per mailbox under `/var/lib/radicale/collections`
  (owned by its own user `radicale`) and the `owner_only` rights: a mailbox reaches its own collections and nothing else.
- **The panel is the front door.** A client signs in at `https://<panel>/cal/<address>/` with basic
  authentication: the mailbox's address and password, checked against the mailbox's stored hash like Dovecot would (the same
  hash, the same limits: ten failures lock an address for fifteen minutes, thirty an IP, an unknown address costs as much time as a
  wrong password, a good check is remembered for a minute and ended by a changed password). The address in the path must be the
  one that signs in, paths with `..`, encoded slashes or backslashes are refused, and the request goes on to Radicale with `X-Script-Name: /cal`
  so the links in its answers are under `/cal/`. One address serves CalDAV and CardDAV.
- **Radicale trusts one secret, not users.** Anyone on a hosting server (a PHP script, a shell) can open
  `127.0.0.1:5232`, so Radicale must not believe a header that names the user. Its sign-in is a small module of ours
  (`xcp_radicale_auth`, read from `/usr/local/lib/xcp`) that accepts any user name with one password: a random secret in
  `/etc/radicale/xcp-secret`, owned by the panel's user and readable by Radicale's group, kept when the installer runs again. The panel passes the
  request on as `<address>:<secret>`; nothing else has the secret, so talking to Radicale directly gets a 401. The customer's cookie and
  forwarding headers are not passed on.
- **Who may use it**: the mailbox must be allowed to sign in, its account active, and its package have the `calendar`
  feature (on in the default list; earlier lists need it added). A demo account reads only (REPORT, PROPFIND, GET, HEAD,
  OPTIONS). The Email page lists the mailboxes with their addresses and how to connect.
- **The data goes with the mailbox.** When the agent applies an account's mail it compares the mailboxes with the ones it
  stored last time, and removes the calendar folders of those that are gone; removing the account removes all of them. The
  removal does not follow links and only removes a folder named like a mailbox address; a failure never stops the mail change.

## Consequences

- Radicale and the panel must be on the same server (a mail server elsewhere has none of this).
- Whoever can read the secret file (root, the panel's user and Radicale's group) can act as any mailbox's calendar;
  they can read the mail itself, too.
- A mailbox's calendars are backed up with the account only if the account's backup includes `/var/lib/radicale`: it does not (not done:
  calendar backups). Moving a mailbox between accounts keeps the data, since the folder is the address.
- Not done: sharing calendars between mailboxes, a web calendar, `.well-known/caldav` redirects (clients use the address),
  and backups of the calendar data.
