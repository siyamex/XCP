# ADR-0216: Invoice editing, part payments, late fees and billing dates

- Status: accepted
- Date: 2026-12-28
- Feature: M4 invoice editing, partial payments, multiple line items, timezone and billing-date boundaries (P1);
  M4 late payment fees (P2)

## Context

An unpaid invoice could only be cancelled and raised again. Money that paid part of an invoice had to be put on the
account's credit by hand. Renewal invoices were one line with no period. `addCycle` used `time.AddDate`, so a subscription
paid until 31 January was paid until 3 March after a month.

## Decision

- **Edit** (`POST /billing/orders/{id}/edit`, admins and resellers for their own store): the lines of a manual or renewal
  invoice, and the due date of any unpaid invoice. The lines are priced again with the invoice's discount and the buyer
  details saved on it; the invoice cannot come to less than what was already paid towards it. A new due date clears the
  reminder stage, so the reminders start again. Other kinds (new, upgrade, add-on, domain) keep their lines: the price is
  what they set up.
- **Part payments**: Mark paid with an amount below what is due records a payment and leaves the invoice open for the rest
  (`part_minor`). Only an account's invoice takes them, so there is always somewhere to keep the money: cancelling such an
  invoice puts its part payments on the account's credit. The last payment settles the invoice as before.
- **Late fee** (store settings `invoicing.late_fee_bp`, `late_fee_days`): once an invoice is that many days past due, a
  "Late payment fee" line of that share of its lines is added, once (`late_fee`), and the invoice is priced again.
- **What renews**: an edited line or a late fee is charged once. The renewal invoice keeps the plain price in
  `recurring_minor`, which is what the subscription renews at.
- **Renewal lines** name the period: "Basic hosting, monthly, 1 Feb 2027 to 1 Mar 2027".
- **Billing dates**: `addCycle` keeps the day of the month, or the month's last day when the month is shorter
  (31 January + a month = 28 February). Dates stay in UTC.

## Consequences

- A period that started on the 31st moves to the 28th after February and stays there; it does not go back to the 31st.
- A refund sends money back the way the last payment came. When an invoice was paid in parts by bank and the rest by card,
  a refund larger than the card part fails at the gateway; refund the rest to credit.
  shortcut: no split of a refund across payment methods; add it if part payments by several methods become common.
