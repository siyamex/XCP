# ADR-0218: Invoices in bulk, and checking payments against Stripe

- Status: accepted
- Date: 2026-12-28
- Feature: M10 bulk operations on invoices and orders (P1); M4 payment reconciliation (P1)

## Context

Every invoice action was one invoice at a time. Nothing compared what Stripe was paid with what the panel recorded, so a
webhook that never came left a paid invoice open, and the customer was reminded and suspended for money they had paid.

## Decision

- **Bulk** (`POST /billing/orders/bulk`): cancel, remind (email the customer now, whatever the reminder stage) or mark paid
  in full by one method, on up to 100 unpaid invoices. Each runs as the single action would, with its checks; each result is
  returned, and one failing does not stop the rest. The orders list has a tick box per unpaid invoice.
- **Reconciliation** (`GET /billing/reconcile?from&to`, the store's staff): lists Stripe's checkouts of the time and, for each
  paid one, finds its invoice by `metadata.order_id` (or `client_reference_id`). It reports: paid at Stripe but open here (the
  webhook was lost), cancelled here, unknown here, a second payment of an invoice paid another way, and a currency that
  differs. It also checks, without Stripe, that each invoice paid in the time has payment records from outside that add up
  to its total less credit. Invoices from before payment records were kept (ADR-0203) are counted, not checked.

## Consequences

- One check reads at most 2000 checkouts; it says when it stopped. PayPal and the store's own gateways have no listing
  here: their payments are checked only against the invoices' own records.
  shortcut: Stripe only; add PayPal's transaction search when a store needs it.
- The check reports; it changes nothing. Marking a lost payment paid is the existing Mark paid.
