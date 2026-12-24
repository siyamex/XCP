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
- [x] A5 **Printable invoices**: an invoice page that prints cleanly (and saves as PDF), with "unpaid", "paid" or "refunded" on it, linked from the emails.
- [x] A6 **Payment methods**:
  - Stripe (exists);
  - PayPal (Orders v2 and webhook);
  - bank transfer with the admin's instructions, which the admin marks paid;
  - credit balance.
- [x] A7 **Credit balance**: the admin adds or removes credit with a reason, refunds can go to credit, and new invoices use credit first.
- [x] A8 **Coupons**: percent or fixed, once or recurring, expiry date, number of uses, which packages and cycles.
- [x] A9 **Upgrade now with proration**: a bigger plan mid-period costs the difference for the rest of the period, and the account moves when it is paid. Downgrades wait for the renewal (exists).
- [x] A10 **Add-ons**: extra disk, mailboxes, databases and so on, sold monthly or yearly on top of a package, and applied to the account's limits.
- [x] A11 **Manual invoices**: the admin bills any account for any lines (setup fees, work done). It can be paid like any other invoice.
- [x] A12 **Client area**:
  - [x] one billing page for the customer: profile, invoices (unpaid first, with "pay"), services with next due date, add-ons, upgrade, credit, cancel (ADR-0173);
  - [x] the same for a reseller's customers: a reseller's own store with their packages and payment keys (ADR-0182).
- [x] A13 **Reports**:
  - [x] income by month, unpaid and overdue totals, monthly recurring revenue, income by package, tax by country, CSV export (ADR-0173);
  - [x] new and cancelled services per month (ADR-0173 addendum; cancellation dates kept from now on).
- [x] A14 **Domain registrars** (ADR-0177):
  - [x] a registrar interface, and one module (Namecheap, which has a sandbox; not tried against it: needs an account);
  - [x] registration when a domain order is paid, and yearly domain renewals with invoices;
  - [x] with no registrar, it stays manual (exists; now also for renewals).
- [x] A15 **Affiliates** (ADR-0178): a referral link per customer, a commission (percent of the first payment or of every payment), and a balance the admin pays out by hand.

## B. App installer

- [x] B1 **Installer for admins and resellers**: they see the catalogue and every account's installed apps, and install into an account they manage. It is not hidden behind "sign in as the customer".
- [ ] B2 **More apps**, pinned by version and SHA-256: Drupal, Nextcloud, PrestaShop, OpenCart, Moodle, phpBB, Matomo, Concrete CMS, Backdrop, MyBB, FreshRSS, Kanboard, YOURLS, Dolibarr and others the engine can run (no Composer at install, no services of their own).
  - [x] FreshRSS (ADR-0175); phpBB was written but taken out: download.phpbb.com challenges non-browser clients (D4);
  - [x] Kanboard and Nextcloud (ADR-0181);
  - [x] YOURLS and Backdrop CMS (ADR-0183);
  - [x] OpenCart (ADR-0184);
  - [x] Concrete CMS (ADR-0185);
  - [x] Drupal (ADR-0186);
  - [x] an app may bring a cron job, made and removed with it: Nextcloud, OpenCart (ADR-0187);
  - [x] Dolibarr: its install pages also run from the command line (ADR-0191);
  - [x] MyBB: its install pages run one by one from the command line (ADR-0192);
  - [x] Matomo: a script does what its web installer's steps do, with Matomo's classes; hourly reports by cron (ADR-0193);
  - [ ] the rest: Moodle (5.x serves from public/ with its own routing), PrestaShop (9.x has no
    release zip on GitHub; 8.2 runs only up to PHP 8.1); see ADR-0175, ADR-0181 and ADR-0187.
- [x] B3 **Installed apps**:
  - [x] one list of every install on the account, with its version and a link to the app's admin (ADR-0176);
  - [x] a backup of the account's files and databases before an update; the update runs only if it worked (ADR-0176);
  - [x] cloning an install to another folder or domain (ADR-0180): WordPress, DokuWiki and PrivateBin; the others need steps of their own;
  - [x] removal (exists: folder emptied, database and user deleted).

## C. Test as people would (after A and B)

- [x] C1 **Customer** (browser on the test server, 2026-12-22: store order with a coupon, bank-transfer invoice, upgrade, renew,
  cancel and undo, affiliate link, app install, every customer page; findings D8, D11, D13, D14):
  - order from the store page;
  - sign in, make a site, mail, a database and an app;
  - pay an invoice, upgrade, use a coupon, cancel;
  - note every unclear word, extra click and dead end.
- [x] C2 **Reseller**: make packages, sell to their own customers, brand the panel, set limits, deal with a customer's ticket.
  Done in the browser (package, customer, brand, ticket both ways, app install for a customer); findings D5 to D7, D12. Not tried: a
  reseller selling through a store of their own (built later, ADR-0182).
- [x] C3 **Hosting provider (admin)**: set up the store (taxes, gateways, cycles, coupons, add-ons), the server and backups, watch reports, handle an unpaid customer.
  Done in the browser: prices and cycles, coupon, bank transfer, removing Stripe, Mark as paid; findings D9, D10. An unpaid customer
  (suspend after the grace days, then removal) is covered by unit tests and billing.py, not clicked through: it needs days to pass.
- [x] C4 **Superadmin**: nodes, staff, SSO, updates, the security centre, plugins.
  Every admin page opened with no errors (D15); a staff login with one area tried end to end (D16). SSO, updates and plugins were
  opened, not used: they need an identity provider, a newer release and a plugin to install.
- [x] C5 Write each finding into section D with who hit it and where.

## D. Findings to fix

(filled in by C)

- [x] D1 Admin orders: the status label showed nothing (`billing.statuses.` lost its placeholder in ADR-0142). Fixed in ADR-0173.
- [x] D2 Store receipt: the seller's address and tax number were dropped from the line (empty template strings). Replaced by the invoice page (ADR-0173).
- [x] D3 Zero-decimal currencies (JPY, HUF, TWD, KRW...): prices are entered and shown with two decimals and Stripe gets the same number, so ¥500 entered is charged as ¥50,000. Fixed in ADR-0173: the store refuses currencies without cents (and three-decimal ones); PayPal gets HUF and TWD in whole units and is offered for them only on whole amounts.
- [x] D4 (provider, app installer) phpBB's download (Cloudflare bot check) refuses the installer's client: the recipe failed on the test
  server and was taken out of the catalogue (ADR-0175 addendum).
- [x] D5 (reseller, app installer) The domain menu for a customer's account was empty: the domain list refused resellers (403).
  Fixed (ADR-0174 addendum).
- [x] D6 (reseller, every job) Job progress never showed: `GET /jobs/{id}` refused resellers (403). Fixed (ADR-0174 addendum).
- [x] D7 (reseller, app installer) "Every installed app" stayed stale after an install until a reload. Fixed (ADR-0174 addendum).
- [x] D8 (customer, affiliates) The affiliate card showed a bare "0" before any referral; it now says "nothing yet".
- [x] D9 (provider, store) Without Stripe the store refused every paid order, though invoices take PayPal and bank transfers: a
  bank-transfer-only provider could not sell. Fixed (ADR-0171 addendum).
- [x] D10 (provider, store settings) A saved Stripe key could not be removed (an empty field keeps it). Added "Remove the Stripe keys"
  (ADR-0171 addendum). Tried in the browser: bank-only store, order, invoice with bank details, Mark as paid, the customer signs in.
- [x] D11 (customer, My plan) After cancelling, an unpaid upgrade invoice still asked to be paid under "No more payments are asked".
  Cancelling now withdraws open upgrade and add-on invoices too (ADR-0172 addendum). The rest of the customer walk was clean: a 20%
  coupon took $5.00 to $4.00 on the order and the invoice, the upgrade was invoiced for the rest of the month, Renew now opened a
  bank-transfer invoice, and Keep my plan undoes the cancel.
- [x] D12 (reseller, account page) Seven red "You do not have permission" cards on a customer's account. The page is now read-only
  for domains and leaves the admin cards out (ADR-0174 addendum). The rest of the reseller walk was clean: a package with a 500 MB
  disk, a customer on it, the brand name on the customer's panel, and a ticket from the customer answered by the reseller.
- [x] D13 (customer, menu) The menu offered every tool, also those the package leaves out; each opened a "no permission" page. The menu
  now follows the package's features (ADR-0179).
- [x] D14 (customer, FTP) The FTP page failed with a server error until someone had connected over FTP once (no Pure-FTPd scoreboard
  yet). Fixed in the agent (ADR-0026 addendum).
- [x] D15 (superadmin) Every admin page opened as the admin with no errors and no failed calls, except two pages that belong to
  other roles (the reseller's DNS template, the customer's My plan) when opened by typing their address.
- [x] D16 (superadmin, staff) A new staff login is sent to change its password first (as intended); after that a "Support desk"
  staff login sees Home and Accounts and is refused server settings. Its home page asked for server status and alerts every minute
  and was refused; it now asks only with the Monitoring area.
- [x] D17 (customer, pages) Seven cards inside customer pages (calendar, mailing lists, WebDisk, PHP extensions, uptime, custom
  directives, own backup destinations) asked the server and were refused when the package lacked the feature. They now follow the
  package too (ADR-0179 addendum).
- [x] D18 (customer, store) When Stripe failed, an order was set aside for a person even when the provider takes bank transfers or
  PayPal. It now stays open as an invoice to pay those ways (ADR-0171 addendum).
- [x] D19 (customer, app installer) WP-CLI printed the database and admin passwords it read into install results, and the new password
  into the WordPress manager's reset result; both are now blanked (ADR-0180). Found while trying clones on the test server.
