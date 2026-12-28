# ADR-0207: One customer, several hosting accounts (D1)

- Status: accepted
- Date: 2026-12-28
- Feature: M3 existing customer checkout, M1 customer registration and profile (P0); decision D1 in docs/audit

## Context

An order made a hosting account and a login for it. A customer who bought a second service got a second login and had to sign in
twice. WHMCS and similar systems have a client who owns many services.

XCP's whole permission model rests on "a user login has one account" (`Principal.Login.AccountID`). A separate client entity would
change every service.

## Decision

- **Linking.** A customer's login can reach other hosting accounts that the same customer owns, listed in `login_accounts`
  (migration 0123).
  - The customer links one on the Security page, with that account's own username and password.
  - A wrong pair and an unknown username get the same answer, and the attempts count against that login's sign-in limit.
  - A login with two-factor sign-in cannot be linked this way, or linking would get past its second factor. The customer signs in
    to that one and links the other way.
  - At most 50 linked accounts per login.
- **Switching.**
  - A session works on one account at a time, kept in `sessions.account_id`.
  - On each request `Authenticate` sets `Principal.Login.AccountID` to that account, if it is still linked. Every service then acts
    on it unchanged.
  - The top bar shows a switch when there is more than one account. Switching reloads the panel.
  - Unlinking leaves the account and its own login as they are.
- **Ordering while signed in.** A customer who opens the store while signed in sees a note. The account their order makes is linked
  to their login when it is provisioned.
  - The store only knows who is signed in when the request carries the session's CSRF token, which only our page can send. Another
    site cannot plant an account in someone's list.
  - Impersonating admins are left out.
- **Unchanged.** Admins, resellers and sub-users have nothing to link. Each account keeps its own invoices, profile and sub-users.
- **Audit:** `auth.account.link`, `auth.account.unlink` and `auth.account.switch`.

## Consequences

- The account's own login still exists and still works. This is a link between logins, not a separate client record. A combined
  "all my invoices" view across accounts is not built.
- Every service already checks `p.Login.AccountID`. One that compared the account's owning login with `p.Login.ID` would refuse a
  linked account, which fails safe.
