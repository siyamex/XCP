# ADR-0171: Invoices before the due date, reminders, credit, PayPal, bank transfer and removal of lapsed accounts

- Status: accepted
- Date: 2026-12-22
- Feature: billing to WHMCS level (docs/plan/TODO-whmcs-parity.md, A4 to A7)

## Context

Until now a renewal existed only when the customer clicked "renew". The store sent one reminder a week before the end. Stripe was the only way
to pay. There was no credit. An unpaid account stayed suspended for ever. A hosting business expects:

- an invoice ahead of time, with a due date and reminders;
- more than one way to pay;
- credit for goodwill and refunds;
- a set time after which unpaid accounts are removed.

## Decision

### An invoice is an order

- An invoice is an order that waits for payment. It has a due date and lines, and it is numbered when it is paid. Invoice numbers stay one
  gap-free sequence of payments, as before.
- `GET /store/orders/{id}/invoice` shows any order, paid or not; the id is the secret, as for the receipt. It shows:
  - the seller, the buyer and the tax parts;
  - the credit used and what is due;
  - how it can be paid now.
- An unpaid invoice shows the current seller block. A paid one keeps the block it was paid under.

### Invoicing settings (`invoicing`)

- **`days_before`**: the daily run raises the renewal invoice that many days before the paid time ends.
  - The invoice is due when the paid time ends, and the customer is emailed with its link (`/store?invoice=<id>`).
  - One renewal invoice is open per subscription. The customer's "renew" button pays the open one rather than making another.
  - With 0, invoices are made only when the customer renews, and the old reminder a week before the end stays.
- **`grace_days`**: days before suspension (3 by default, as before).
- **`terminate_days`**: removes a suspended account that many days after the grace days. It removes the files, mail and databases. It is off
  (0) unless the admin sets it, and it must be at least 7.
- **`bank`**: bank transfer instructions. When set, invoices offer bank transfer. The admin marks such an invoice paid (method `bank`).

### Reminders

- An unpaid invoice gets a reminder on its due date, and 1, 3 and 7 days after.
- Each is sent once. When the run missed days, only the latest stage reached is sent.

### Credit

- Credit is a ledger per account and currency (`credit_ledger`). The balance never goes below zero.
- The admin adds or takes away credit, with a reason.
- A new invoice uses credit first, as much as there is. When the credit covers it all, the invoice is paid at once (method `credit`).
- The customer can also put credit they got later towards an open invoice.
- Cancelling an invoice (the admin's button, the customer stopping renewal, or a removed account) gives its credit back.
- A refund can go to credit, which works for bank-transfer orders too. Credit used on a refunded order always goes back to credit.

### PayPal (Orders v2)

- The admin saves a REST app (client id and secret, sealed), with a sandbox switch.
- `POST /store/orders/{id}/pay {"method":"paypal"}` makes a PayPal order for what is due and returns PayPal's approval page.
- When the customer comes back, the store page calls `paypal-capture`, which takes the money. A capture is accepted only when PayPal reports it
  complete, for this invoice, for exactly the amount due and in its currency. Anything else goes to the admin as needs attention.
- A PayPal payment is refunded through PayPal.
- PayPal's webhooks are not used. A customer who approves and then never comes back is not charged: PayPal only takes the money at the capture.

### Stripe

- Stripe is unchanged. It charges what is due after credit, and its event is checked against that amount.
- Every paid order records how it was paid: `stripe`, `paypal`, `bank`, `credit` or `free`.

## Not done

- Partial payments other than credit. A bank transfer for part of an invoice is noted by the admin, with credit.
- Stripe's saved cards and automatic charging: the customer pays each invoice.
- PayPal's webhooks, and its subscriptions.
- A PDF made on the server: the invoice page prints, and the printout can be saved as PDF.
- None of this was run against Stripe or PayPal: only against fakes.

## Verification

Unit tests:
- an invoice raised ten days before and not earlier, written about, and not raised twice;
- credit used first, with Stripe charged the rest;
- reminders on the due date and three days late, once each;
- a refund to credit;
- the next invoice paid from credit alone;
- cancelling, which returns the credit;
- suspension, then removal after the set days and not before;
- another customer's invoice refused;
- PayPal: settings, the approval link, the capture, a second capture that changes nothing, the refund through PayPal, and a capture for the
  wrong amount sent to the admin;
- PayPal's amount format, including currencies with no decimals.

## Addendum: a store without Stripe (TODO D9)

Found when setting the store up as a provider: a new hosting order or a domain order was refused ("online payment is not set up yet")
unless Stripe was set up, even when PayPal or a bank transfer could take it. Renewals already fell back to the invoice. Now new orders do
the same: without Stripe, an order that PayPal or a bank transfer can pay is recorded and the visitor lands on its invoice
(`/store?order=<id>`), which shows the PayPal button and the bank details. A bank transfer is confirmed by the admin with Mark paid, which
makes the account as before. Only when no way to pay is set up is the order refused (409 payments_off).

Unpaid orders are not cancelled after a while, so a bank transfer can take days; the admin cancels one by hand.

Also found then (TODO D10): once a Stripe key was saved it could not be removed, because an empty field keeps the saved key. The settings
take `stripe_remove`, and the Stripe card has a "Remove the Stripe keys" button; PayPal is turned off by clearing its client id, as
before. When Stripe is set up but can't open a payment page, the order still goes to "needs attention" rather than falling back to the
invoice; that's left as it was.

## Addendum (2026-12-23): Stripe down, other ways still open

- When the Stripe page can't be made (Stripe down, a revoked key) and the amount can be paid by PayPal or a bank transfer, a store or
  domain order stays waiting for payment and the store shows its invoice, as when Stripe is off. Before, the order was set aside for a
  person and the visitor saw "try again later".
- Paying an invoice by card in that case answers `payments_failed` ("pay by another way below") and leaves the invoice open; before, it
  was set aside for a person too, which also took the bank transfer away.
- With no other way, nothing changes: the order is left for a person.
