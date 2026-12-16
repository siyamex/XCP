# ADR-0144: Refunds and disputes seen from Stripe

- Status: accepted
- Date: 2026-12-16
- Feature: ADM-DEV-05, after ADR-0143 (closes two gaps named in ADR-0134)

The signed webhook now also handles two events, matched to the order by the payment intent kept when it was paid (an unknown payment changes nothing; each
event id is applied once):

- `charge.refunded`: a full refund (made here or in the Stripe dashboard) marks the order refunded, so it leaves the revenue and cannot be refunded again; a partial
  refund is only noted on the order ("Partly refunded at Stripe: 200 of 500").
- `charge.dispute.created`: the order is flagged **Disputed** with Stripe's reason and a note to answer it in the Stripe dashboard; the summary counts disputed
  payments that were not refunded. The order's status, the account and the subscription are not touched: suspending a customer over a dispute is the admin's decision.

Add the two events to the webhook endpoint in the Stripe dashboard (the settings page text names `checkout.session.completed` only; add these as well).

Not done: a dispute that is won or lost (`charge.dispute.closed`) is not followed, so the flag stays until the admin deals with it by hand (there is no clear button yet);
an `amount` refunded in several partial steps adds nothing up. Unit-tested against signed fake events; not run against Stripe.

## Addendum: clearing the flag

`POST /billing/orders/{id}/dispute-cleared` and a "Clear dispute" button on the order remove the flag and its note once the admin has dealt with the dispute in the Stripe
dashboard (409 `not_disputed` when there is none). Audited; nothing else changes. The outcome (won or lost) is still not recorded.
