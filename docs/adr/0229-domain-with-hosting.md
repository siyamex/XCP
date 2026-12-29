# ADR-0229: A domain registered or transferred with the hosting, on one invoice

- Status: accepted
- Date: 2026-12-29
- Feature: M3 domain registration with hosting, M3 domain transfer with hosting, M3 domain search during checkout, M9 new service ordering (P1)

## Context

A customer who wanted hosting and a new domain placed two orders and paid twice. The hosting form did not say
whether the domain was free. Signed-in customers had no way into the store from their own pages.

## Decision

- A hosting order takes `domain_action`: `register` (with `domain_years`, 1 to 10) or `transfer` (with
  `auth_code`). Empty means the customer has the domain already, as before.
- The domain goes through the same checks as a domain order on its own, factored into `checkDomainBuy`: sold
  here, free (or registered elsewhere, for a transfer), not being bought by someone else, and a full holder
  when a registrar is set. Its price, converted to the order's currency when the store has rates (ADR-0228),
  becomes a line on the hosting order. Tax is worked out on the whole.
- A child domain order (`parent_id` set, amount 0, no invoice number of its own) is recorded with it. When the
  hosting order is paid, `payBundled` marks the child paid in the same transaction and queues it. The
  existing registrar pipeline (ADR-0177, ADR-0211, ADR-0224) then registers or transfers it, or leaves it for
  the admin to do by hand.
- When the hosting account is made, the child order and its domain registration are linked to it, whichever
  job finishes first.
- A free trial comes without a domain, since the trial invoice is empty.
- The order form gets a choice: I have it, register it, or transfer it. It checks the name when the field is
  left and shows whether it is free and what it costs, and the quote includes the domain.
- The customer's plan page gets an "Order something new" card into the store. Orders placed while signed in
  are already added to the login (ADR-0207).

## Consequences

- One hosting package per order, with its domain and add-ons. Several hosting packages in one cart are not
  done. `shortcut: one package per checkout; a multi-package cart needs one order to make several accounts.`
- Migration 0137 adds `orders.parent_id`.
