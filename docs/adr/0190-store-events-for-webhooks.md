# ADR-0190: Store events for webhooks

- Status: accepted
- Date: 2026-12-24
- Feature: TODO-whmcs-parity B3

## Context

Webhooks (ADR-0105) told a receiver about accounts: made, suspended, terminated, over quota. They said nothing about money, so a
host's own accounting, CRM or chat alert could not learn that an invoice was paid or late without polling the API.

## Decision

- Two new events a webhook may ask for:
  - `order.paid`: an order or invoice of the store (new, renewal, upgrade, add-on, domain) was paid, by card, PayPal, bank transfer
    marked by the seller, or credit. Sent once per order, after the payment is saved; a replayed payment event sends nothing.
  - `invoice.overdue`: an unpaid invoice is 1, 3 or 7 days past due, at the same time as the customer's reminder email.
- They go to the webhooks of the store that sold the order: the admins' for the admins' store, a reseller's for theirs. This is the
  same owner as for account events.
- The payload has no `account` object. `data` has `order_id`, `amount_minor`, `currency`, `email` and, depending on the event,
  `kind`, `method`, `account_id` (empty for a new order whose account is not made yet), `due_at` and `days_late`.

## Consequences

- A receiver that wants the account of a paid new order waits for `account.created`, which follows.
- Refunds, disputes and cancelled invoices send nothing yet.
