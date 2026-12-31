# ADR-0265: Simpler clients, accounts, packages and domains

Status: accepted (2026-12-31)

## Context

Common work took more steps than in cPanel/WHM, WHMCS and Plesk. A new account
showed every field at once, the account list had no actions, adding a domain
began with choosing its kind, and a client's invoices were on another page.

## Decision

- **Account list** (as WHM's List Accounts): the domain first, "Log in" on each
  row, and under "Manage" the package, password and suspension.
- **New account** (as WHM's Create a New Account): domain, package, username
  suggested from the domain, a generated password and the email. The rest is
  under "More options". The sign-in details to send are shown at the end.
- **Client page** (as WHMCS's client profile): the account's page has a tab
  with what the client pays, their bought domains, credit and invoices.
- **Add domain** (as cPanel's Create a New Domain): one box. A name below one
  of the account's domains is a subdomain, any other a new website, and a tick
  makes it show an existing website.
- **Package**: the name and five limits; the rest is under "More limits".

## Consequences

- Nothing changed in the API: the old forms' choices are all still there.
- "Log in" asks for the admin's password only when it was not given lately, and
  first says that it ends the admin's own session.
