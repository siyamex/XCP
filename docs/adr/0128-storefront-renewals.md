# ADR-0128: Storefront, stage 2: renewals

- Status: accepted
- Date: 2026-12-16
- Feature: ADM-DEV-05, after ADR-0127

## Context

Stage 1 sells a package once. Hosting is paid by period, and an account that stops paying must stop running.

## Decision

- A package's billing cycle is **once** (as before), **monthly** or **yearly** (`store_prices.cycle`). A paid order of a renewing package creates a
  **subscription** for the account (`subscriptions`): the price and currency are fixed when it was bought (a later price change does not touch it),
  with `paid_until` one period ahead.
- **Renewing is public**: `POST /store/renew {username, email}`. A suspended customer cannot sign in, so there is no login; the username and the
  email of the order must match, and a wrong pair gets the same `no_subscription` answer as an unknown name. It opens a Stripe Checkout for a
  `renewal` order. Paying an account that is not yours is possible and harmless.
- **The renewal is added only by the signed webhook**, with the same rules as ADR-0127 (event id seen once, session, amount and currency must
  match). The period is added to the later of `paid_until` and now, so paying early loses no days. The order turns active in the same
  transaction, so a replay adds nothing.
- **Suspension**: a daily job (`billing.renewals`, 04:23) suspends an account three days after `paid_until` and marks the subscription
  `suspended`. Paying a renewal unsuspends the account only when the subscription is marked suspended: **an account an admin suspended by hand
  is never lifted by a payment** (the job leaves such an account as it is). A subscription whose account is gone is deleted.
- Admin: the package row has a billing choice, the order list shows renewals.

## Not done

- **No reminders**: nobody is told that the paid time ends or that the account was suspended (no emails). The suspended account's notice names the
  store page.
- No proration, no changing package or cycle, no cancel button, no refunds; the admin cannot move `paid_until` by hand yet.
- A free renewing package (price 0) renews on request with no payment.
- Stripe only against a fake; the daily job is unit-tested with a moved clock, not seen running on a server over days.
