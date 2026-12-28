# ADR-0203: A payments record, part refunds, and the billing fixes from the audit (B1–B6)

- Status: accepted
- Date: 2026-12-28
- Feature: the broken behaviour B1–B6 in docs/audit/BROKEN_FUNCTIONALITY.md

## Context

The audit found six faults in support and billing.

- **B1.** Removing an account deleted its tickets.
- **B2.** Revenue counted the part of an invoice paid from credit.
- **B3.** A refund rewrote the month in which the invoice was paid.
- **B4.** Two renewal invoices could be raised for the same period.
- **B5.** Any tax ID got the EU reverse charge.
- **B6.** "Mark as paid" always recorded a bank transfer.

Behind B2, B3 and B6 there was one missing piece. An invoice was the only record of money. It had one payment and at most one
refund, which was always the whole amount.

## Decision

- **A payments table (migration 0117).** It has one row per payment or refund. Each row holds:
  - the method: stripe, paypal, bank, cash, cheque, card, other or credit;
  - the amount and the reference;
  - a note, who recorded it, and when.
- **What writes payment rows:**
  - Paying an invoice records the part not paid from credit.
  - Stripe's payment intent and PayPal's capture are the reference.
  - The migration writes the rows the old invoices imply. It splits a refunded invoice the way the old refund did: the card part
    to the card, the credit part to credit.
- **Part refunds.** `orders.refunded_minor` is how much has gone back so far. `refunded_at` is set only once all of it has.
  - A refund gives back a stated amount, or by default all that is left.
  - The money goes back the way it came first, up to what came from there and was not yet given back. The rest goes to credit.
  - With `to_credit`, all of it goes to credit.
  - Each refund has its own Stripe or PayPal idempotency key, `refund-<order>-<n>`.
  - The final write checks that `refunded_minor` has not changed. Two refunds sent at once then count once.
- **Refunds made in the Stripe dashboard.** Stripe's `charge.refunded` event carries the total refunded. We record only what is not
  recorded yet.
- **B2: revenue.** Revenue is the payments minus the refunds to the card or PayPal. A refund to credit keeps the money in the store
  as the customer's credit.
- **B3: refunds in their own month.** The reports and the CSV take each refund row off in the month it was made, with the tax in
  proportion. A closed month never changes.
- **B6: recording a payment by hand.** "Mark as paid" opens a small form under the order:
  - how the money came;
  - a reference;
  - a note.
  It records the whole amount due, and nothing else: a part payment goes on the account's credit. The refund form takes an amount
  and a note. The invoice lists its payments and refunds.
- **B1: tickets outlive their account.** Migration 0116 rebuilds `tickets` with `account_id ... ON DELETE SET NULL`. The messages
  are copied across. The ticket keeps the opener's name.
  Rows left behind by deletes made with foreign keys off (the sqlite3 shell's default) do not stop the upgrade: a gone account
  becomes NULL, and a message whose ticket is gone is not copied (found on the test VM, where 114 such messages stopped xcp-api).
- **B4: one open renewal invoice.** The check for an open renewal invoice runs again inside the write transaction, and writes run
  one at a time. There is no unique index, because an existing duplicate would make that migration fail.
- **B5: VIES.** The reverse charge needs the buyer's VAT number to be valid at VIES (the EU's VAT number check). Results are kept in
  memory:
  - a valid number for 24 hours;
  - an invalid one for an hour;
  - a VIES error is not kept, so the next invoice asks again.
  While VIES is down, the invoice charges VAT.

## Consequences

- An invoice can now be refunded several times. `refunded` on an order means all of it went back.
- The dashboard's revenue for this month subtracts refunds made this month, including refunds of earlier sales. It no longer drops
  an invoice that was refunded later.
- A known limit, recorded as a `shortcut:` comment in `Refund`:
  - Stripe's event can arrive before our own refund is written.
  - The card part is then recorded from the event, and our refund stops with `refund_raced`.
  - If that refund also had a credit part, the admin must give that credit again by hand.
- The tax of a part refund is rounded down. Over several parts it can differ from the invoice's tax by a cent.
