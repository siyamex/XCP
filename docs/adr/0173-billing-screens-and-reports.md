# ADR-0173: Billing screens for customers and admins, the invoice page, and reports

- Status: accepted
- Date: 2026-12-22
- Feature: billing to WHMCS level (docs/plan/TODO-whmcs-parity.md, A5, A12, A13)

## Context

ADR-0170 to ADR-0172 added billing cycles, tax, invoices, credit, PayPal, coupons, add-ons, upgrades and manual invoices to the API. None of
it was on a screen. The admin also had no figures beyond the summary tiles, and nothing to hand to an accountant.

## Decision

### One invoice page (`/store?invoice=<id>`, `/store?order=<id>`)

- Every order is shown as an invoice. This covers new orders, renewals, upgrades, add-ons, manual invoices and domains.
- The id in the address is the secret, as before. Links in emails, PayPal's return, Stripe's return and the client area all open this page.
- The invoice shows:
  - who it is from and who it is to;
  - its lines, discount, net, tax (or the reverse-charge note), total, credit used and what is left to pay;
  - its due date and its status.
- A paid invoice says how it was paid.
- To pay, it offers the methods that are set up:
  - card (Stripe);
  - PayPal;
  - bank transfer, with the instructions and the invoice id as the reference.
- Coming back from PayPal (`&paypal=1`) captures the payment once. A cancelled payment says so and offers the methods again.
- The page prints cleanly: the buttons are hidden when printing. This is the printable invoice (A5); no PDF is made on the server.
- A paid new order still says "Your hosting is ready" with the sign-in button, above the invoice.

### The order form

- The customer picks the billing period from the package's cycles.
- They can apply a coupon.
- They can give details for the invoice (name, company, address, country, tax number). This is optional and folded away.
- The price shown comes from `POST /store/quote`, so the discount and the tax are known before paying. Typing in other fields doesn't ask
  for a new quote, which keeps the coupon rate limit for guessing.

### My plan (client area)

The page now has:

- the credit balance;
- the invoices to pay, each with "Pay" and, when credit is available, "Pay from credit";
- the plan change:
  - "Upgrade now" appears only for a bigger package on the same period and currency;
  - every other change is chosen for the next renewal, as before;
- add-ons for sale and the ones the account has, with a stop button;
- the details on invoices. The same card is reused for the admin.

### Store and billing (admin)

The page now has these cards:

- **Tax, invoices and PayPal**:
  - tax rules by country, tax added on top or included, home country and the EU reverse charge;
  - the invoicing days and the bank instructions;
  - the PayPal keys. The secret is never shown again.
- **Packages for sale**: every period, plus prices for the other periods of a package.
- **Coupons**: packages and periods are picked by ticking them, not by typing ids.
- **Add-ons for sale**.
- **Billing** in each renewing account opens:
  - its credit, with a form to add or take credit;
  - a new invoice, with free lines and a due date;
  - its add-ons;
  - its details on invoices.
- **Orders**:
  - every kind is named;
  - an open invoice can be cancelled;
  - a paid one can be refunded to the card or PayPal, or to the account's credit.
  - The status label lost its placeholder in ADR-0142 and showed nothing; it is fixed.

### Reports (`GET /billing/report`, `GET /billing/invoices.csv`)

- For the invoices paid between two dates, the report has:
  - by month and currency: invoices, total, net, tax, paid from credit, refunded;
  - by package or item;
  - tax by buyer country and rate, with reverse-charge sales apart. These are the lines of a VAT return, EU OSS included.
- It also has what is owed now (open invoices less credit), how many invoices are overdue, and what renews each month (MRR). MRR covers
  active, not-stopped subscriptions and add-ons, each divided by its months.
- The CSV has one line per invoice for an accountant.
  - Amounts have two decimals, as the rest of the store shows them.
  - Text that a spreadsheet would run as a formula (`=`, `+`, `-`, `@`) starts with an apostrophe.
- Both cover up to five years. The defaults run from the first of this year to today.

## Consequences

- Only English strings were added. The other languages fall back to English until they are translated.
- The store keeps every amount in cents, and the screens multiply what is typed by 100. A price in yen was therefore sent to Stripe 100
  times too big.
  - Prices, add-ons, coupons, manual invoices, credit and domain prices now refuse currencies without cents (JPY, KRW and the rest of
    Stripe's zero-decimal list) and the three-decimal ones (KWD, BHD and others).
  - Prices saved earlier in such a currency stay until they are next saved.
- PayPal takes HUF and TWD in whole units only. It now gets `amount / 100` for them (it got the amount in cents before), and it is offered
  for them only when the amount has no cents.

## Addendum (2026-12-22): new and cancelled services

The report also counts, by month, new services (first orders paid and not refunded) and cancellations (customers who stopped the
renewing). A subscription's row goes with its account, so the date a customer cancelled is kept in its own table
(`subscription_cancellations`, migration 0107); taking the cancellation back removes it. Cancellations made before this change have no
date and are not counted.
