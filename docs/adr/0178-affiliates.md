# ADR-0178: Affiliates

- Status: accepted
- Date: 2026-12-22
- Feature: TODO-whmcs-parity A15

## Context

Hosting sellers grow through customers who refer others. WHMCS has an affiliate system: a link per customer, a commission, and a balance
the seller pays out.

## Decision

- **The program** is a billing setting: a commission in basis points of an order's amount before tax (at most 50%), and whether it is
  earned on every payment of a referred account or only the first. A zero percent means no program.
- **Joining.** A customer (role user, with an account) joins from My plan and gets an 8-character code and the link `<store>/store?ref=<code>`.
- **The link.** The store page keeps a `ref` from the link for 60 days in the browser and sends it with a hosting or domain order. The order
  records the affiliate. An unknown or old code is ignored, so the order still goes through, with no commission.
- **Earning.**
  - When an order is paid, in the same transaction that marks it paid, a commission is recorded once per order.
  - The first order earns it through the affiliate recorded on it.
  - With "every payment", later invoices of the account made by that order earn it too (renewals, upgrades, add-ons, manual invoices).
    This works through `affiliate_referrals`, filled when the order's account is made.
  - An affiliate never earns on their own account.
- **Refunds.** A refund removes the order's commission if it has not been paid out yet. A commission already paid out is left to the admin.
- **Paying out.** The admin sees each affiliate's referrals, what is owed and what was paid, in each currency. They pay by hand, then click
  "Mark paid out", which marks every pending commission paid.

## Consequences

- One unit test covers the whole path:
  - joining, and the program switched off;
  - a commission on the first order, and none for an unknown code;
  - none on a later invoice with "first only", and one with "every payment";
  - a refund removing a commission;
  - the admin list, paying out, and paying out twice.
- Not done:
  - a payout as account credit;
  - a minimum balance before paying out;
  - a hold period before a commission is due;
  - cookie consent text: the code is stored in the browser's local storage, not a cookie, and is sent only with an order.
- Not tried in a browser yet (TODO C).
