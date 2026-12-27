# ADR-0196: Leech protection for password-protected folders

- Status: accepted
- Date: 2026-12-27
- Feature: USR-WEB-11 (P5)

## Context

A customer who sells access to a password-protected folder (ADR-0025) loses out when one buyer passes the password around. The
access logs already record, for every request, the user name that passed the password and the visitor's address
(`vhost_combined`), and xcp-logd already reads those logs every minute for bandwidth (ADR-0012).

## Decision

- A protected folder gets `max_ips`: the most addresses one user may sign in from within two hours. 0, the default, is off.
  The most allowed is 100.
- xcp-logd reads each access log line with a user and a status below 400. It finds the deepest folder with leech protection
  that the path is in. It records the user's address in `leech_logins`, and drops rows older than two hours. A user seen from
  more addresses than allowed is locked:
  - the user is marked `locked` in the domain's web settings;
  - the site is applied again, and a locked user is left out of the folder's password file, so it gets 401;
  - an audit event `domain.leech_locked` is written;
  - the customer gets a notice, `leech_locked`, which the admin and resellers can edit like the other notices.
- The customer unlocks a user on the protected folders card, or gives it a new password, which also unlocks it. Saving the
  card keeps a lock unless one of those is asked for.
- Only folders with leech protection are tracked, and only addresses. Passwords and paths are not stored.

## Consequences

- Locking waits for xcp-logd's minute and for the site job, so a shared password works for a minute or two longer.
- Visitors behind one proxy or carrier NAT count as one address. One person moving between networks counts as several, so the
  limit should leave room.
- Lines xcp-logd cannot save to the leech table are not read again. The bandwidth count of the same lines is not affected.
- No redirect to a page of the customer's choosing, which cPanel offers. A locked user just gets the password prompt.
