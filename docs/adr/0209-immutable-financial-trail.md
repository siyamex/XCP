# ADR-0209: An immutable financial trail

- Status: accepted
- Date: 2026-12-28
- Feature: immutable financial audit trail (P0)

## Context

Audit events are chained, so an edit to the event log shows. The invoices themselves are rows in `orders`, updated in place. Any code
path, a bug or a hand-run SQL statement could change what a paid invoice says was charged, or delete it, and nothing would refuse.

## Decision

The database refuses it, with triggers (migration 0124):

- Once an order has an invoice number, these never change: the number, the amounts (`amount_minor`, `price_minor`,
  `discount_minor`, `net_minor`, `tax_minor`, `credit_minor`), the currency, the tax name, rate and reverse charge, the lines, the
  buyer, `paid_at` and `seller_id`. The seller's details may be filled in once, from empty; after that they are frozen too.
- A numbered order cannot be deleted.
- The `payments` table is append-only: no update, no delete.

What happens after the invoice is written beside it, never over it: refunds are new payments rows plus `refunded_minor` and
`refunded_at`; disputes set `disputed_at`; the status and detail track the service, not the money.

Unpaid orders have no number, so they can still be repriced, credited or cancelled.

## Consequences

- A mistake on a paid invoice is corrected with a refund (and a new invoice), as an accountant would expect.
- A test that needs a backdated invoice must drop the trigger first (`reports_test.go` does).
- A trigger only guards against the panel and anyone using it through SQL; someone with the database file can still remove it.
  Tampering that deep shows in the chained audit log and in backups.
