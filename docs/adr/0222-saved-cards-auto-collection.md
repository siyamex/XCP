# ADR-0222: Saved cards and automatic collection

- Status: accepted
- Date: 2026-12-28
- Feature: M11 automatic payment collection, M4 payment failures and retries, M5 recurring or tokenised payments (P1)

## Context

Every invoice was paid by the customer by hand. A renewal not paid in time suspended the site even when the customer
would have been happy for their card to be charged.

## Decision

A store switches on **Charge saved cards** (Invoicing `auto_charge`). Then:

- Its Stripe Checkout pages set `payment_intent_data[setup_future_usage]=off_session`, with a new Stripe customer
  (`customer_creation=always`), or with the customer the account already has. Stripe shows the customer that the card is
  kept for later payments.
- When the paid checkout's event arrives, the panel reads the payment's card from Stripe and keeps only the ids (customer,
  payment method), the brand, the last four digits and the expiry, per hosting account in `saved_cards`. For a new order
  the card waits on the order until its account is made.
- The daily billing run charges each open invoice of an account with a saved card: a `PaymentIntent` with
  `off_session=true, confirm=true` on the due date, then again 3 and 7 days later; three attempts in all. Each attempt is
  counted before it is made, with its own idempotency key, so a crash never charges twice in one day.
- Charged: the invoice is paid as by a checkout (method stripe, the payment kept for refunds). Refused, or the bank asks
  the customer to confirm: the failed-payment email (ADR-0214) with the pay link, and the gateway log.
- If the run never got Stripe's answer, the `payment_intent.succeeded` event of a charge it made (metadata `auto=1`)
  pays the invoice.
- The customer sees the card on My plan and can remove it: it is detached at Stripe and forgotten here. A removed account's
  card goes with it.

## Consequences

- Only Stripe cards are saved; PayPal, bank transfer and the store's own gateways stay paid by hand.
- The retry times are fixed (0, 3, 7 days). A card is not charged by hand from the admin pages; the admin waits for the run
  or marks the invoice paid.
- Not tried against Stripe's live or test API from here: the requests follow Stripe's documented fields and are tested
  against a fake.
