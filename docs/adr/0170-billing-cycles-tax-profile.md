# ADR-0170: Billing cycles, the customer's billing details, and tax per order

- Status: accepted
- Date: 2026-12-22
- Feature: billing to WHMCS level (docs/plan/TODO-whmcs-parity.md, A1 to A3)

## Context

Before this, the store had one price per package: once, monthly or yearly. It had no billing details for customers. Its only tax was one rate
in the seller block, included in every price. Hosting companies sell on quarterly to three-yearly cycles. They need the buyer's name, address
and tax ID on an invoice. They charge tax by the buyer's country, and some add it on top of the price. EU sellers must not charge VAT to a
business in another member state (the reverse charge).

## Decision

### Cycles

- A package is sold on any of these cycles, each with its own price:
  - once;
  - monthly, quarterly, half-yearly (`semiannually`);
  - yearly, two-yearly (`biennially`), three-yearly (`triennially`).
- Prices are kept in `store_cycles`. `store_prices` keeps the currency, the blurb, whether it is for sale, and the default cycle, which stays in
  `price_minor` and `cycle` for clients that know only those.
- "Once" cannot be mixed with recurring cycles.
- The customer picks a cycle when ordering.
- A plan change at renewal keeps the cycle when the new package is sold on it, else it takes that package's default.

### Billing details

- `billing_profiles` holds name, company, address, city, region, postcode, country (ISO code), tax ID and phone per account.
- The order form may send them. They are copied to the account when it is made, and the customer (or the admin) changes them later.
- Each order keeps the details it was made with (`orders.buyer`), so an old invoice does not change.

### Tax

- The settings gain `tax`:
  - rules by the buyer's country (name and rate), with `*` for every other country;
  - whether prices exclude tax;
  - the seller's country;
  - whether to apply the EU reverse charge.
- With no rules, the old single rate in the seller block applies as before.
- An order's amount is split when it is made and stored: list price, discount, net, tax (name and rate), reverse charge, total.
- `amount_minor` stays the total to pay. The receipt shows the stored parts. Orders from before keep the old computation.
- The reverse charge applies to a buyer with a tax ID whose country is in the EU but is not the seller's, when the seller's own country is in
  the EU. With prices that include tax, the tax is taken out of the price.
- The tax ID is not checked against VIES.

### The orders table

- It is rebuilt with new kinds for what comes next (`domain_renewal`, `manual`, `upgrade`, `addon`) and with columns for credit, coupon, due
  date, payment method, invoice lines, reminders and a PayPal order. Those are used by the following steps.
- A subscription's `amount_minor` is now the list price of one period, before tax and discount. For orders made before, that is the same
  number.

## Not done (next steps of the same plan)

- Invoices raised before the due date, and reminders.
- Credit, coupons, PayPal and bank transfer.
- Upgrades, add-ons and manual invoices.
- Reports, registrars and affiliates.
- The screens.

## Verification

Unit tests:
- the tax split: none, the old single rate, rates on top by country, only listed countries, the reverse charge on prices with and without tax,
  a same-country business, a discount before tax;
- the rules are checked;
- cycles, including "once" refused next to recurring ones;
- an order on a three-yearly cycle with a German buyer: the charge sent to Stripe, the subscription (list price, cycle, three years), the
  profile copied to the account, and a receipt that keeps the old details after the customer changes them;
- the customer cannot use the admin's call.
