# ADR-0101: Temporary support access

- Status: accepted
- Date: 2026-12-12
- Feature: ADM-SUP-02 (temporary support access: a time-limited admin login link for a helper)

## Context

A host sometimes needs someone outside the team to look at the panel for a few
hours: a contractor, a support person of a software vendor. Sharing the admin's
password, or making a staff login (ADR-0089) and remembering to remove it, are the
usual answers, and both leave access that outlives the help.

## Decision

- **A link, made by a full admin** (not by a staff login), with a note (who and why),
  one or more of the staff areas (accounts, dns, mail, databases, monitoring: the
  closed set of ADR-0089, so never the firewall, backups, settings, resellers,
  impersonation or the root terminal) and a time of 1 to 72 hours (8 by default). At
  most twenty at a time. The token (160 bits) is in the answer that makes the link and
  nowhere after: the database keeps its SHA-256, and the audit log never has it.
- **Opened once, with no password and no second factor**: the helper opens
  `/support/<token>`; the panel signs in the link's own helper login, a staff
  login named `support` and eight hex digits (made with the link, with a random password that
  nobody sees, so no password sign-in can ever succeed), with a session that ends
  when the link does. A token that is wrong, used, expired or revoked gets the
  same 401. The link replaces the second factor: the admin who made it had one, and
  the helper's login is exempt from the policy that makes admins set up two-factor
  sign-in (it could not be met by someone who is there for an hour). Anyone who
  has the link before it is opened can use it, so it goes to the helper alone; the
  page says so, and shows from where it was opened.
- **Ended by the admin at any time**: revoking ends the helper's sessions at once, locks
  the login and makes the token useless. An ended or expired link and its login stay in
  the list for a day, then both are deleted. Everything the helper does is audited as
  that login, with the note, and the opening is audited with the address.
- The names `support` + eight hex digits belong to this feature: no other login may take one, and
  they are not listed or counted as staff.

## Consequences

- The helper's session is a staff session: the router's closed table of what each area
  opens decides, and a new admin route is closed to the helper until it is added there.
- A helper cannot make another link or staff login, and cannot see the list of links.
- Not done: a link that is limited to one address, a notice to the admin when it is opened
  (the audit log and the list show it), and a link for a reseller's customer
  account (impersonation exists for that, ADR-0024).
