# ADR-0134: Store refunds

- Status: accepted
- Date: 2026-12-16
- Feature: ADM-DEV-05, after ADR-0133

## Decision

- Stripe's paid event carries the payment intent; it is kept on the order (only from the order's own session, never from an event for another one).
- `POST /billing/orders/{id}/refund` (admin) asks Stripe for a **full refund** of that payment. The idempotency key is the order id, so a repeated call or
  a retry after a timeout is the same refund; the order records `refunded_at` and the audit log the intent. One refund per order.
- **The service is not touched**: the account is not suspended and the subscription not shortened. A refund of a renewal leaves the extra period
  on the subscription until the admin moves the paid date (ADR-0130) or suspends the account. This is a choice, not an oversight: an automatic
  rule would be wrong for a goodwill refund.

## Not done

- No partial refunds, no refund reasons, no refund by the customer, no handling of Stripe's own refund or dispute events (a refund made in the
  Stripe dashboard does not show here; disputes are not seen at all).
- Orders paid before this change, free orders and bank-transfer orders have no payment to refund (409 `not_refundable`).
- Receipts of a refunded order are unchanged and do not say "refunded".
- Unit-tested against a fake Stripe (one call with the right intent and key, a second refused, forbidden for others, free order, a payment intent
  from a foreign session ignored); never run against Stripe.
