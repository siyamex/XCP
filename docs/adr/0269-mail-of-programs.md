# ADR-0269: Mail of an account's programs counts, and cannot use another customer's address

Status: accepted (2026-12-31)
Amends: ADR-0028, ADR-0160

## Context

The hourly limit, the hold and the check of the sender's address applied to
mailboxes that sign in (587, 465). A script could use PHP's `mail()`, the
`sendmail` command or port 25 of this server without any of them, write as
another customer, and have the message signed with that customer's DKIM key. It
could also connect to other mail servers itself.

## Decision

- **Port 25** asks `xcp-mailpolicy` at the end of each message. For a client on
  this machine it finds the user of the connection in `/proc/net/tcp`. A
  hosting account's message counts for the account, with its mailboxes. A
  connection whose program has closed it already is refused for now (450): the
  kernel no longer says whose it was. Mail from other machines and from the
  system's own services goes on as before.
- **sendmail and `mail()`** go through a content filter, `xcp-mailpolicy
  filter`, one recipient at a time. The user is in the first `Received` line,
  which Postfix writes. The filter asks the policy service and hands the
  message to port 25, where it is scanned and signed. Over the limit, or held,
  it stays in the queue and goes when there is room.
- **The sender** may not be in another account's domain (or under it), at the
  server's own name except as `<username>@<server>`, or empty. Port 25 refuses
  it; for sendmail the address becomes `<username>@<server>`. Rspamd signs only
  when the sender's domain matches the From line, so a forged From line is not
  signed either. Addresses elsewhere stay allowed: many sites use them.
- **Port 25 of other servers** is for Postfix and root only, by default. A
  saved firewall setting keeps its value.
- If the policy service is down, port 25 lets mail through, as before, and
  sendmail's mail waits.

## Consequences

- Newsletters sent by scripts now meet the package's limit. The rest waits in
  the queue instead of being lost.
- `xcp-mailpolicy` runs in the server's network namespace to read
  `/proc/net/tcp`; it can still open Unix sockets only.
- Users of containers (UID 100000 and up) that share the host's network must
  sign in on port 587.
- On a node, an account whose mail was never applied has no limits file, and
  so no limit.
