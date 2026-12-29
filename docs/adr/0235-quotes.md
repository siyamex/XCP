# ADR-0235: Sales quotes that become invoices

- Status: accepted
- Date: 2026-12-29
- Feature: M9 quotes (P2)

## Context

`POST /store/quote` only previews a price. A host could not offer a customer a price for custom work (a site move,
a dedicated server) and have the customer agree to it before being billed.

## Decision

- Admins send a customer of the admins' store a **quote** (`quotes`, migration 0142): a title, 1 to 50 lines (the
  same rules as a manual invoice), a currency, a note, and a validity of 1 to 90 days. The customer gets the
  `quote_new` email, which stores can rewrite like the other emails.
- The customer sees open and past quotes on the plan page (`GET /me/billing/quotes`). They may **accept** or
  **decline** a waiting one:
  - accepting raises a manual invoice of the quote's lines, due in 7 days. Tax is worked out then from the
    billing details, and credit is used first. The invoice opens for payment;
  - the quote is claimed before the invoice is raised, so a double click raises one invoice. If raising fails,
    the claim is undone.
- Staff list the quotes, with each one's state and invoice, on the orders tab, and may withdraw a waiting one.
  A waiting quote past its date shows as expired and can no longer be accepted.
- A customer's waiting quotes go with their account; decided ones stay as history.

## Consequences

- Quotes are for the admins' store only, as manual invoices are (ADR-0172).
  `shortcut: no reseller quotes; open them to resellers with manual invoices.`
- No PDF of a quote; the plan page shows its lines.
