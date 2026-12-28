# ADR-0208: Staff permissions for billing, per action

- Status: accepted
- Date: 2026-12-28
- Feature: M10 role-based permissions (P0): per-action permissions in billing

## Context

Staff logins (ADR-0089) are admins limited to areas. The router decides, route by route, whether a staff login may use a route, and
a route in no area is closed to staff. Billing was in no area, so a billing clerk had to be a full admin, able to do everything.

## Decision

There are three billing areas. An admin gives them to a staff login, or to a support link, like the other areas.

- **Billing (`billing`):**
  - see orders, invoices, subscriptions, reports, the invoice CSV, domain registrations, prices, add-ons, coupons, an account's
    credit, add-ons and billing profile;
  - raise invoices, cancel them, record payments (mark as paid), retry, mark domains registered, clear disputes;
  - edit an account's billing profile.
- **Refunds and credit (`billing_refunds`):** refunds, adding or taking account credit, the affiliates list and payouts. This is
  money going out, so it is kept apart from the desk.
- **Store settings (`billing_settings`):** prices, add-ons, coupons, domain prices, subscription dates and cancelling, and the
  store's settings: gateways, tax, bank details.

The two extra areas only make sense together with Billing, because the orders list is in Billing. A staff login without Store
settings does not see the Settings tab of the billing page.

Every route keeps its admin-only check. A reseller's store is the reseller's own and does not use staff areas.

## Consequences

- A new billing route stays closed to staff until it is placed in an area on purpose. `TestStaffRoutesAreRealAndClosedByDefault`
  checks that each listed route exists.
- There are no named permission groups. Each staff login gets its areas directly, as before.
