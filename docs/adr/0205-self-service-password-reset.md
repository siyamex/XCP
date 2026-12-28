# ADR-0205: Self-service password reset

- Status: accepted
- Date: 2026-12-28
- Feature: M1 password reset, M12 password reset emails, M13 secure password reset (P0 in docs/audit/MISSING_FEATURES.md)

## Context

A customer who forgot their password needed an admin or reseller to set a new one. Every hosting panel and billing system lets the
customer do it from the sign-in page.

## Decision

- **Asking for a link.** "Forgot your password?" on the sign-in page opens `/reset-password`.
  - The customer gives a username or an email address. An email address matches up to five active logins, ignoring case.
  - The answer is always 204, and the email is sent after the reply. Neither the answer nor its timing tells a caller whether the
    login exists.
  - Limits: 10 requests per IP address in 15 minutes, and 3 emails per login an hour, so no one can fill an inbox.
- **The link** is `https://<panel host>:<port>/reset-password?token=…`.
  - It is built from the panel's own name, never from the request's Host header. A caller chooses the Host header, so trusting it
    would let them make the link point elsewhere (reset poisoning).
  - The token is 32 random bytes, and only its SHA-256 is kept, in `password_resets` (migration 0121).
  - A link works for an hour and only once. A new link ends the earlier ones.
  - The panel sends `Referrer-Policy: no-referrer`, so the token does not leak to other sites.
- **Setting the password.**
  - The new password must meet the same password policy as everywhere else.
  - All of the login's sessions end.
  - Two-factor sign-in stays as it was: a reset does not get anyone past a second factor.
  - A wrong token counts as a failed sign-in from that address.
  - The request and the reset are both audited: `auth.password.reset_requested` and `auth.password.reset`.

## Consequences

- The link always uses the server's own panel name. A reseller's customer who signs in on a branded host gets a link to the
  server's name instead.
- The reset email goes out directly, not through the job queue, because the auth package has no queue. If the mail server is down,
  the customer asks again.
