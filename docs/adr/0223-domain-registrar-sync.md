# ADR-0223: Domains as the registrar has them: status, lock, privacy, transfer code, holder

- Status: accepted
- Date: 2026-12-28
- Feature: M7 registrar synchronisation and status, domain lock and privacy, EPP/auth codes, WHOIS contact management;
  M11 domain expiry synchronisation; M9 domain management in the portal (P1)

## Context

A domain sold here had a local end date that nobody compared with the registrar's, and the customer could change only its
name servers (ADR-0211). Locking it, hiding the holder, getting the code to move it away or changing the holder meant asking.

## Decision

The `Registrar` interface gains `Info`, `SetLock`, `SetPrivacy`, `AuthCode` and `SetContact`.

- Namecheap: `domains.getInfo` (end date, status, WhoisGuard) with `domains.getRegistrarLock`; `domains.setRegistrarLock`;
  `whoisguard.enable` / `disable` (mail forwarded to the registration's address); `domains.setContacts` (the four
  contacts, as at registration). Namecheap's API has no command for the transfer code, so it answers `409 by_hand`.
- A bridge (ADR-0211) gets the actions `info`, `set_lock`, `set_privacy`, `get_auth_code` and `set_contact`.

The daily billing run first asks the registrar about each domain registered there and not checked for 20 hours (200 a
run): its end date replaces the local one (a domain renewed elsewhere is not invoiced; one past its end is active again
when the registrar says so), with the registrar's status, lock and privacy. A domain that cannot be asked keeps the error
on itself, and the run goes on.

The owner (bought for their account or with their confirmed email) and the admins switch the lock and privacy, read the
transfer code (asked of the registrar each time, never stored, recorded in the audit log) and change the holder, under
My plan and the admin's domain list.

## Consequences

- Not tried against Namecheap's sandbox from here; the commands and fields are those of Namecheap's API documentation,
  tested against a fake.
- A domain at a registrar other than the one set now still reads `409 by_hand`, as for name servers.
