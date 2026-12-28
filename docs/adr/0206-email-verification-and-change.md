# ADR-0206: Email verification and self-service email change

- Status: accepted
- Date: 2026-12-28
- Feature: M1 email verification (P0) and the email change part of M1 self-service account management

## Context

A login's email address is where password resets go (ADR-0205), but nothing confirmed the address, and a customer could not change
it themselves.

## Decision

- **A login's address is confirmed once a link mailed to it is opened.**
  - `logins.email_verified_at` holds when that happened (migration 0122).
  - A trigger clears it whenever the address changes in any other way, for example an admin's edit.
- **Changing the address.** The Security page's "Email address" card takes the new address and the current password.
  - A link goes to the new address. The new address becomes the login's only when the link is opened.
  - Until then, the old address stays, and password resets go to it. Someone who has a session but not the password cannot redirect
    the resets.
- **Confirming the current address.** The same card offers "Email me a link to confirm it".
- **The links.**
  - Each link works for a day and only once. A new link ends the earlier ones.
  - Only the token's hash is kept, in `email_checks`.
  - At most three links an hour per login.
  - Links are built from the panel's own address, as reset links are.
  - The `/verify-email` page confirms only when the person presses the button. Mail scanners that open links must not use up the
    token.
- **Audit:** `auth.email.change_requested`, `auth.email.check_requested` and `auth.email.verified`.

## Consequences

- A password reset still goes to an address that was never confirmed. Refusing resets until an address is confirmed would lock out
  every existing customer.
- A store order does not yet send a confirmation link by itself. The customer confirms from the Security page.
