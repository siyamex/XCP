# ADR-0215: Catalogue and checkout options

- Status: accepted
- Date: 2026-12-28
- Feature: M6 product categories, setup fees, configurable options at order, hidden products, custom product fields,
  free trials, ordering restrictions (P1, P2); M6 manual approval, fraud checks, terms acceptance (P1)

## Context

A package was either on sale or not, at one price per cycle. A host could not group packages, charge a setup fee, offer a
trial, sell a plan only to people given its link, limit how many are sold, ask the buyer a question, or hold a suspicious
order before it is set up.

## Decision

- **Per package** (`store_prices`): a category (the store groups by it), a setup fee (on the first invoice only; the
  subscription renews at `recurring_minor`, never with the fee), hidden (sold only by `/store?package=<id>`), free trial days
  (renewing cycles only), stock (`-1` no limit; a paid order takes one), once per customer (by email, cancelled orders do not
  count; a trial package is always once), approval, and up to 5 questions. Answers are kept on the order by label, so editing
  the questions later does not change old orders.
- **Add-ons at order**: in the admins' store the buyer can tick add-ons (same currency as the package). They are on the
  first invoice and are made active with the account. Not with a trial, and not in a reseller's store, since add-ons are the
  admins'.
- **Trial**: the first invoice is zero; the account is set up with `paid_until` = now + the trial, and the renewal invoice
  comes as for any subscription.
- **Terms**: when the store has a terms URL, the order must send `accept_terms`; the order keeps the time and the URL.
- **Order checks** (store settings `fraud`): refuse orders from listed emails, `@domains`, IPs or CIDR ranges (409
  `order_refused`, nothing is placed); hold for review every order, orders from throwaway email domains, from listed
  countries (the billing profile's country), or past N orders from one IP in a day. A held order is paid as usual and then
  waits in Needs attention with the reason; "Approve" (the existing Try again) sets it up. A package with approval is held
  the same way.

## Consequences

- The throwaway domain list is short and built in.
  shortcut: a fixed list; a store that needs more lists domains in Block.
- The country is the one the buyer types; there is no IP geolocation.
- Holding happens after payment, so a refused-after-review order is refunded by hand.
