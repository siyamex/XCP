# ADR-0172: Coupons, add-ons, upgrade now with proration, and manual invoices

- Status: accepted
- Date: 2026-12-22
- Feature: billing to WHMCS level (docs/plan/TODO-whmcs-parity.md, A8 to A11)

## Context

The store sold a package at one price and nothing else. A hosting business also needs to:

- run promotions;
- sell extras on top of a package;
- move a customer to a bigger plan before the renewal;
- bill for one-off work.

## Decision

### Coupons (`/billing/coupons`)

- Each coupon has a code, which is stored in upper case and matched in any case.
- It is either `percent` (a value in basis points; 1000 = 10%) or `fixed` (minor units, in one currency). A fixed coupon never takes the
  price below zero.
- It can be limited by:
  - an expiry time;
  - a maximum number of uses;
  - a list of packages and a list of cycles (empty means all of them).
- A coupon is checked when the order is placed, and counted as used when a new order is paid. An order that is never paid uses nothing.
- A `recurring` coupon also takes its discount off every renewal of that subscription, even after the coupon expires or is used up. A coupon
  that is not recurring applies to the first period only. Deleting a coupon ends its recurring discounts.
- `POST /store/quote` returns what an order would cost, with tax and with the coupon, so the order form can show it before payment. It is
  public. It is rate limited only when a coupon is given, which stops anyone guessing codes.

### Add-ons (`/billing/addons`, `/me/billing/addons`)

- An add-on has a name, a price, a currency, a cycle and the limits it raises, such as `{"disk_mb": 10240}`.
  - Only numeric limits can be raised: disk, inodes, bandwidth, domains, mail, databases, FTP, cron, CPU, memory, processes, IO and PHP
    workers.
  - Yes/no limits and lists (shell, PHP versions) can't be raised; they belong to the package.
- A customer orders an add-on from the client area, which makes an invoice due now (kind `addon`).
  - When it is paid, a row in `account_addons` copies the add-on's limits and price, and the account is applied again.
  - If the admin later changes the add-on, customers who already have it keep what they bought.
- `plans.EntitlementsOf(package, account)` adds an account's active add-ons to its package's limits. Every place that used to read an
  account's limits from its package now calls it.
  - A limit the package leaves unlimited stays unlimited.
  - Moving an account to another package uses the target package's plain limits for its checks, as before.
- Add-ons renew on their own cycle. The daily run does this, with the same `days_before` and `grace_days` as packages:
  - it raises the renewal invoice;
  - it lapses an unpaid add-on once the grace days are over, cancels its open invoice and applies the account again;
  - it ends an add-on the customer stopped once its paid time is over.
- Only an account billed here (one with a subscription) can buy an add-on, because renewals are raised from the subscription.

### Upgrade now (`POST /me/billing/upgrade`)

- A customer can move to a bigger package now: one with the same cycle and currency and a higher price.
- The invoice (kind `upgrade`) is for the difference in price, times the share of the paid period still left. It is never more than one
  whole period.
- When it is paid, the account moves to the package. The subscription then renews at the new package's price for that cycle, and the paid
  time does not change.
- A newer upgrade cancels an open one; any credit used on the old one is returned.
- A smaller or different-cycle package is still chosen for the next renewal (ADR-0140), with no proration.

### Manual invoices (`POST /billing/invoices`)

- The admin bills an account for 1 to 50 lines, due in 0 to 90 days. A line can be negative (a discount), but the total must be above zero.
- Tax comes from the account's billing details, exactly as for a renewal.
- Credit is used first. If credit covers it all, the invoice is paid at once. Otherwise the customer is emailed the link to pay.
- Once paid, the invoice is done: nothing is set up (kind `manual`).

## Consequences

- The provisioning job now branches on the order kind. Before, any kind other than `renewal` or `domain` would have tried to make a new
  account.
- Job logs are written after the commit. The job log needs the single write connection, so logging inside a transaction would deadlock.
- Not done here:
  - a coupon that applies to add-ons;
  - proration for add-ons (they start a full period when paid);
  - downgrade refunds.

## Addendum: cancelling withdraws open upgrade and add-on invoices (TODO D11)

Found in the customer walkthrough: after "Cancel at the end of the period" My plan said "No more payments are asked" but still listed the
unpaid upgrade invoice with a Pay button. Cancelling (by the customer or the admin) and removing an unpaid account now withdraw the
account's unpaid upgrade and add-on invoices as well as its renewal ones; credit used on them goes back, as for any cancelled invoice.
