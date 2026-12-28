# ADR-0214: Billing emails, logs and failure notices

- Status: accepted
- Date: 2026-12-28
- Feature: M12 email templates, email sending log, failed payment notifications (P1); M11 job failure notifications (P1);
  M5 gateway logs and failed payment handling (P1); M9 billing notification preferences (P2)

## Context

The store's emails were fixed English text in Go. They were kept in `billing_emails` (ADR-0204), but nobody could read that table
from the panel. A payment a gateway refused told nobody. A job that failed for good was seen only by someone who opened the
Jobs page.

## Decision

- **Every email has a kind** (`hosting_ready`, `invoice_reminder`, `payment_failed`, …) and named variables. A store (the
  admin's or a reseller's) can replace a kind's subject and body. `{{name}}` is filled from the kind's variables, plus
  `{{subject}}` and `{{body}}` (the built-in text), `{{store_url}}` and `{{email}}`. So a store can wrap the built-in text in its
  own greeting and signature without rewriting it. An empty template is the built-in text again.
- **Customers may switch off optional kinds**: reminders, the "renews soon" notice and receipts. They cannot switch off
  invoices, suspensions, removal or "hosting ready". The choice is kept by the address the store writes to, since that is what
  `notify` knows.
- **Email log**: the store's staff can list the emails, by address or state, read them and send one again as a new email.
- **Gateway log**: each request to a gateway bridge (pay, refund) is recorded with its answer or error. So is each signed
  callback and each Stripe failure event. Unsigned callbacks are not recorded, so anyone on the internet cannot fill the log.
- **Failed payments**: a gateway callback with `status: failed` (and an optional `reason`), or Stripe's
  `checkout.session.async_payment_failed`, sends the buyer a `payment_failed` email with the pay link. It is sent once per event
  id (a unique index on `gateway_log.event_id`), and only while the invoice is still open.
- **Failed jobs**: a new alert kind, `job_failed`, opens one alert per job kind that failed for good in the last day. It shows
  the count and the last error, goes through the alert contacts (email, Slack, Discord, Telegram, webhook) and closes by itself
  a day later.

## Consequences

- PayPal's own capture errors are shown to the buyer on the spot and are not in the gateway log.
  shortcut: PayPal calls are not logged; add them if PayPal disputes need a trail.
- Templates are plain text; no HTML emails.
