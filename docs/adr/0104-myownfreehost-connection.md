# ADR-0104: Connection to a MyOwnFreeHost reseller account

- Status: accepted
- Date: 2026-12-13
- Feature: requested by the owner (no backlog id): connect a MyOwnFreeHost reseller account to the panel and test the connection

## Context

MyOwnFreeHost (iFastNet) is a free hosting service with a small reseller API
(https://api.myownfreehost.net/, unofficial documentation). A host that runs XCP and also resells
MyOwnFreeHost wants to make, suspend and remove those accounts from one place.

The API has quirks that shape the design: every call answers HTTP 200, so success is in the body;
it only accepts calls from one allowed IP address; some calls take `user` (the name chosen when the
account was made) and some the host's own `hname_12345678`; and it cannot list accounts.

## Decision

- **Admin only.** One saved login (API user and password from the reseller panel's API page), kept in
  the `mofh.connection` setting with the password sealed (secretbox). The API never returns it; the
  admin sees whether a login is saved and the first characters of the user. The audit log records
  the change and the switches, not the login. An empty password on save keeps the saved one.
- **The host's address is fixed** (`panel.myownfreehost.net/json-api/`, with the documented `:2087`
  address tried when the first does not answer). The login goes out as basic auth, so nothing in the
  API or the settings can point it elsewhere, and redirects are never followed.
- **TLS is checked.** The host's certificate lapses now and then, so a per-connection switch skips
  the check; it is off by default, a failed check is reported as its own state (`tls`) that says
  so, and the page warns when the switch is on.
- **Test the connection** (`POST /mofh/test`) asks `version.php` (no login) and then `listpkgs.php`
  with the login, and sorts the answer: `ok` (with the plan names), `unreachable`, `tls`,
  `ip_not_allowed` (with the address the host saw), `bad_credentials` or `failed`. The host gives
  the "API key invalid" answer both for a wrong login and for an address that is not allowed, so
  that state says so. The test works on a login typed in, on the saved one, or on a mix.
- **Account calls**: make (`createacct.php`), suspend with a reason, unsuspend, remove (the host
  wants it suspended first; the panel refuses earlier), change password (`passwd.php`), change plan
  (`changepackage.php`, plan name in lower case as the host wants), plus the plan list and the
  domain check. Data goes in the POST body, never the address, since it carries passwords.
  A host that refuses is a 409 with a code (`mofh_failed`, `mofh_ip_not_allowed`, ...) and the panel's
  record stays as it was.
- **The panel keeps its own record** of the accounts it made (`mofh_accounts`: the name chosen, the host's
  `vpusername`, domain, plan, email, status), because the API cannot list them. Passwords are not kept.
- **Not built**: callbacks (the host's webhook; no callback URL is set), the ticket calls, the CNAME
  domain validation and the "domains of a user" calls.

## Consequences

- The host only accepts calls from the address in its Allowed IP list, so the panel must run on that
  server (or the address must be added). A test from anywhere else reports `ip_not_allowed` or
  `bad_credentials`, which says nothing about whether the login is right.
- Account calls were written from the documentation's cURL examples and are tested against a fake host
  (unit tests). Only `version.php` was seen answering for real; the calls that need the login have not
  been run against the live service.
- The host allows three accounts a person; the panel records up to fifty.
