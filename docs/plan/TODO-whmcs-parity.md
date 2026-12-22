# TODO: billing to WHMCS level, the app installer, then a human test pass

Asked on 2026-12-22: build what a hosting business needs from billing and the client area (WHMCS-like), finish the app installer, then test the
whole panel as a customer, a reseller, a hosting provider (admin) and the superadmin, write down every gap or awkward step, and fix them.

Order: code everything (A, B), then test (C), then fix (D). Nothing is pushed until the owner says so.

## A. Billing and the client area

The store today (ADR-0127 to ADR-0145) has these pieces:

- packages for sale, Stripe checkout, one-off or monthly/yearly;
- orders that double as receipts;
- renewals the customer starts, reminders, and suspension when unpaid;
- refunds, disputes, plan changes at renewal, and domains registered by hand.

What is missing for a hosting business:

- [x] A1 **Billing cycles**: monthly, quarterly, half-yearly, yearly, two-yearly and three-yearly, each with its own price per package; the customer picks one when ordering.
- [x] A2 **Billing profile**: name, company, address, country, tax ID and phone per account. It is asked for when ordering and can be changed in the client area.
- [x] A3 **Tax**:
  - tax rules by country (name and rate), and prices with or without tax;
  - EU reverse charge for businesses with a tax ID;
  - the tax line, seller and buyer on every invoice.
- [x] A4 **Invoices before payment**:
  - the daily job raises the renewal invoice N days before the paid time ends, with a due date;
  - the customer pays it from the client area or the email link;
  - reminders: issued, due, and 1, 3 and 7 days overdue;
  - suspension after the grace days (exists), and termination after N more days (off unless the admin sets it).
- [ ] A5 **Printable invoices**: an invoice page that prints cleanly (and saves as PDF), with "unpaid", "paid" or "refunded" on it, linked from the emails.
- [x] A6 **Payment methods**:
  - Stripe (exists);
  - PayPal (Orders v2 and webhook);
  - bank transfer with the admin's instructions, which the admin marks paid;
  - credit balance.
- [x] A7 **Credit balance**: the admin adds or removes credit with a reason, refunds can go to credit, and new invoices use credit first.
- [ ] A8 **Coupons**: percent or fixed, once or recurring, expiry date, number of uses, which packages and cycles.
- [ ] A9 **Upgrade now with proration**: a bigger plan mid-period costs the difference for the rest of the period, and the account moves when it is paid. Downgrades wait for the renewal (exists).
- [ ] A10 **Add-ons**: extra disk, mailboxes, databases and so on, sold monthly or yearly on top of a package, and applied to the account's limits.
- [ ] A11 **Manual invoices**: the admin bills any account for any lines (setup fees, work done). It can be paid like any other invoice.
- [ ] A12 **Client area**:
  - one billing page for the customer: profile, invoices (unpaid first, with "pay"), services with next due date, add-ons, upgrade, credit, cancel;
  - the same for a reseller's customers.
- [ ] A13 **Reports**: income by month, unpaid and overdue totals, monthly recurring revenue, new and cancelled services, and income by package.
- [ ] A14 **Domain registrars**:
  - a registrar interface, and one module (Namecheap, which has a sandbox);
  - registration when a domain order is paid, and yearly domain renewals with invoices;
  - with no registrar, it stays manual (exists).
- [ ] A15 **Affiliates**: a referral link per customer, a commission (percent of the first payment or of every payment), and a balance the admin pays out by hand.

## B. App installer

- [ ] B1 **Installer for admins and resellers**: they see the catalogue and every account's installed apps, and install into an account they manage. It is not hidden behind "sign in as the customer".
- [ ] B2 **More apps**, pinned by version and SHA-256: Drupal, Nextcloud, PrestaShop, OpenCart, Moodle, phpBB, Matomo, Concrete CMS, Backdrop, MyBB, FreshRSS, Kanboard, YOURLS, Dolibarr and others the engine can run (no Composer at install, no services of their own).
- [ ] B3 **Installed apps**:
  - one list of every install on the account, with its version and a link to the app's admin;
  - a backup of an install (files and database) before an upgrade;
  - cloning an install to another folder or domain;
  - removal (exists?).

## C. Test as people would (after A and B)

- [ ] C1 **Customer**:
  - order from the store page;
  - sign in, make a site, mail, a database and an app;
  - pay an invoice, upgrade, use a coupon, cancel;
  - note every unclear word, extra click and dead end.
- [ ] C2 **Reseller**: make packages, sell to their own customers, brand the panel, set limits, deal with a customer's ticket.
- [ ] C3 **Hosting provider (admin)**: set up the store (taxes, gateways, cycles, coupons, add-ons), the server and backups, watch reports, handle an unpaid customer.
- [ ] C4 **Superadmin**: nodes, staff, SSO, updates, the security centre, plugins.
- [ ] C5 Write each finding into section D with who hit it and where.

## D. Findings to fix

(filled in by C)
