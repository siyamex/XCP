# ADR-0182: A reseller's own store

- Status: accepted
- Date: 2026-12-23
- Feature: TODO-whmcs-parity A12

## Context

The store (ADR-0127 and after) sold only the admins' packages, with the admins' Stripe and PayPal keys. A reseller could not sell to
their own customers: they had to take payments elsewhere and make each account by hand.

## Decision

- **Every sale has a seller**: `orders.seller_id` and `subscriptions.seller_id`, empty for the admins' store, else the reseller's login
  id (migration 0108). The seller travels in the request's context and decides whose settings, packages and invoice numbers are used.
- **Settings per store.** A reseller's Stripe key and webhook secret, PayPal, bank transfer, tax, seller details, store page words and
  invoicing (early invoices, grace days, removal) are kept under their own setting key. The registrar and the affiliate program stay
  the admins' alone: a reseller's save leaves them out.
- **Packages.** A reseller prices and sells only packages they own; the admins' store only the admins'.
- **Public addresses.** The store page and its API take `?seller=<reseller username>`: `/store?seller=shop1`, and
  `/api/v1/store/stripe-webhook?seller=shop1` for the reseller's Stripe webhook. An unknown name, a name that is not an active reseller,
  or an admin's name is 404. Links the server makes (Stripe return pages, invoice emails, PayPal) carry the seller.
- **Payments only count for their own store.** A Stripe event is checked with the secret of the store its address names, and marks an
  order paid only when the order belongs to that store; refund and dispute events only find that store's payments. A reseller who knows
  an admin order's id cannot mark it paid with their own webhook secret.
- **Accounts.** A paid reseller order makes the account as that reseller, so their privileges and limits apply; a reseller without the
  right to make accounts gets the order marked "needs attention". Renewals, suspensions and removals of a reseller's customer are
  done as that reseller.
- **Invoice numbers** start at 1 for each store (unique on seller and number).
- **The daily run** goes over each store with customers or open invoices, by that store's settings. One store failing does not stop the
  others.
- **Not in a reseller's store:** coupons (refused), affiliates (a referral link is ignored), add-ons, domains, manual invoices and the
  admins' account credit tools. The admins' reports and alerts count the admins' store only.
- **Customers** see their reseller's store on My plan: its packages to upgrade to, its invoices and ways to pay.
- **UI.** Billing is in the reseller menu. A reseller sees the summary, payment settings, prices, subscriptions and orders of their store,
  with the store and webhook addresses that name them.

## Consequences

- Existing data is the admins' store: every old order and subscription gets an empty seller.
- A reseller's reports (income by month, tax, CSV) are not built; their summary tiles are.
- An account moved from one owner to another keeps the seller of its subscription.
- Tested by unit tests (catalogues, prices, coupon refusal, the success address, order lists, the cross-store webhook, the owner of the
  new account, invoice numbers, the daily run by the reseller's grace days). Not tried against a real Stripe account.
