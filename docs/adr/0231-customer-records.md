# ADR-0231: Customer groups, own fields, duplicates, saved addresses, own prices and cycle changes

- Status: accepted
- Date: 2026-12-29
- Feature: M1 customer groups, custom customer fields, duplicate detection, multiple addresses; M2 custom pricing
  per customer; M4 billing cycle change (P1)

## Context

A customer was an account with a billing profile. A store could not give a group of customers (charities,
partners) a lasting discount, keep its own facts about a customer, see when one person signed up twice, keep more
than one address, give one customer their own price, or let a customer move to yearly billing.

## Decision

- **Customer groups** (`customer_groups`, up to 50 per store): a name and a discount in basis points. A customer is
  in at most one. The discount comes off the rest of a renewal or add-on renewal after any coupon, rounded half up.
  Removing a group leaves its customers in none.
- **A customer record** (`customer_meta`, one row per account, gone with the account): the group, the store's own
  fields, and up to 5 labelled addresses. The store defines its fields in its settings (`customer_fields`, up to
  10, id `^[a-z0-9_]{1,30}$`); staff may fill in only fields that are defined. The customer edits their own saved
  addresses (`/me/billing/addresses`); the invoice address stays the billing profile's.
- **Possible duplicates** (`GET /billing/duplicates`): customers of the store who share an email, a phone number
  (7 or more digits, compared as digits), a tax ID, or a name and postcode. Up to 200 sets. It only lists them.
- **An own price**: staff set a subscription's renewal amount (`amount_minor` on `PUT /billing/subscriptions/{id}`,
  0 to 1,000,000.00). Renewals already reuse the subscription's amount, so it holds until the package or cycle
  changes.
- **A cycle change**: a customer picks another cycle of their current package (`cycle` on `PUT /me/billing/plan`).
  It is stored as `subscriptions.next_cycle`. The next renewal is raised at that cycle's price, and paying it moves
  the subscription to that cycle. Choosing a new package and a new cycle together is refused; choosing one clears
  the other.

## Consequences

- `shortcut: the group discount is applied to renewals and add-ons, not to the first order; apply it in Place when
  stores ask for it.`
- Shared emails are often on purpose (one person, two logins). The list is a hint for staff, not a block.
- Migration 0139.
