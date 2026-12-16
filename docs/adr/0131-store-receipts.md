# ADR-0131: Store receipts

- Status: accepted
- Date: 2026-12-16
- Feature: ADM-DEV-05, after ADR-0130

## Decision

A paid order gets a running number (`orders.invoice_no`, unique, the highest plus one, given in the same transaction that marks it paid, so a replayed
event or a retry keeps the number it has). `GET /store/orders/{id}/receipt` (public; the order id is the secret, as for the order's status)
returns the number, date, package, domain, email and amount; 404 until paid. The store page shows it when the order is paid or active, with a
Print button (the browser's print, so "save as PDF" works).

## Not done (said plainly)

- **It is a receipt, not a tax invoice**: no seller name or address, no tax or VAT line, no customer address. Many countries require those on an
  invoice; this does not meet that. A seller block and tax rates are the next step if you need them.
- Numbers are one sequence for new orders and renewals; there is no yearly reset or prefix. Gaps are possible only if a row is deleted by hand.
- No PDF made by the server and no email attachment; the "hosting ready" mail does not link to it.
- Unit-tested (unpaid has none, numbers 1 and 2 in payment order, a replay keeps its number); not run in the VM e2e or a browser.
