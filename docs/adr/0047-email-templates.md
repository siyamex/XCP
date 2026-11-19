# ADR-0047: Email templates gain certificate notices, the sender's brand, preview and a test mail

- Status: accepted
- Date: 2026-11-19
- Feature: ADM-UI-05 (email templates for notifications: welcome, suspension, quota, SSL, etc.)
- Builds on: ADR-0027 (welcome message), ADR-0033 (customer notices), ADR-0046 (branding)

## Context

Welcome, suspension, reactivation and usage messages were already editable
per admin and reseller. Missing were SSL messages, the brand in what
customers receive, and a way to see a text before customers do.

## Decision

- **Two new notices**, sent from the hourly `messages.usage` job (same
  on/off switch):
  - `ssl_failed`: AutoSSL could not get a certificate for one of the
    account's domains (`ssl_status = failed`, AutoSSL on). It goes out
    once per domain, and again only after the domain worked once more.
    "Skipped" (DNS on purpose elsewhere) is no news.
  - `ssl_expiring`: an uploaded certificate expires within 14 days, once per
    certificate and expiry date. Automatic ones renew by themselves.
  - Both use the new variables `{{name}}` (the domain) and `{{date}}`.
- **The brand in messages:** `{{product_name}}` and `{{footer}}` come from
  the sender's branding: the account owner's (a reseller's over the admin's),
  else "XCP" and nothing. All built-in texts now end with a signature
  `-- / {{product_name}} / {{footer}}`. Texts admins or resellers wrote
  themselves are not changed.
- **Preview and test** (`POST /messages/preview`, `POST /messages/test`):
  either fills any subject and body with sample values and the sender's
  brand. The test mails it to the sender's own login address with
  `[test]` before the subject. Every editor on the Messages page (welcome,
  notices, broadcast) has both buttons.

## Consequences

- A customer with several failing domains gets one message per domain, once.
- Messages are still plain text; HTML mail with a logo is not done.
- Not done: per-package texts, and texts for the panel's own security mail
  (there is no password-reset mail yet).
