# ADR-0238: Bundles: a package with add-ons at a deal price

- Status: accepted
- Date: 2026-12-29
- Feature: M2 product bundles (P2)

## Context

A buyer could choose a package, its cycle, add-ons and a coupon. A host could not offer "hosting plus extra disk
plus a licence for one price" as a single thing to buy.

## Decision

- A **bundle** of the admins' store (`store_bundles`, migration 0143, up to 20) is a name, a blurb, a package on
  one cycle, up to 5 add-ons, and an optional coupon that gives the deal price. It reuses what the order already
  has:
  - the price is the order form's own pricing of those parts;
  - the deal is an ordinary coupon. Its restrictions, limits and expiry apply as usual, and it takes its discount
    off the package, as coupons do.
- Saving a bundle prices it, so every part must be on sale. `/store/plans` lists the bundles that still price
  (`bundles`). A bundle whose package, add-on or coupon is gone leaves the store by itself.
- The order and the price preview take `bundle`. On the server, its package, cycle, add-ons and coupon replace
  whatever the buyer sent, so the coupon code is never shown on the store page and cannot be changed.
- The store page shows bundles above the packages, with the saving. Choosing one opens the order form locked to
  its cycle and add-ons, with no coupon or currency choice. Admins manage bundles on the products tab.

## Consequences

- Someone who learns the coupon code can still use it on its own. Restrict the coupon to the bundle's package
  and cycle to keep it to the deal.
  `shortcut: a bundle's coupon is not tied to the bundle; add a bundle-only flag to coupons when stores ask.`
- No bundles for reseller stores, which have no add-ons or coupons.
