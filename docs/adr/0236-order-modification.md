# ADR-0236: Staff change an unpaid hosting order

- Status: accepted
- Date: 2026-12-29
- Feature: M3 order modification (P2)

## Context

Staff could change the lines and due date of an unpaid manual or renewal invoice (ADR-0216). A new hosting order
placed on the wrong package or cycle, or one agreed at another price, could only be cancelled, and the customer
asked to order again.

## Decision

- `POST /billing/orders/{id}/edit` also takes `package_id`, `cycle` and `price_minor` for an unpaid **new hosting
  order of one line**:
  - another package of the store, in the order's currency;
  - another cycle the package is sold on;
  - its own price (0 to 1,000,000.00), which the subscription also renews at. Left out, it is the package's store
    price for the cycle.
- The order is priced again with its discount (no more than the new price) and the buyer's tax. It cannot come to
  less than what was already paid towards it. The change is audited (`store.order_modify`).
- The Stripe page opened for the old amount is dropped. The customer opens a new one from the invoice. A payment
  on the old page still arrives, but at the wrong amount, so it goes to **needs attention**, as before.
- An order with add-ons, a trial or a bundled domain is refused (`409 not_modifiable`). It is cancelled and placed
  again.
- The orders tab's edit form shows the package, cycle and price fields for new orders.

## Consequences

- The username and domain of an order stay as ordered.
