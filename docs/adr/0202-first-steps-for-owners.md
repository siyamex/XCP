# ADR-0202: First steps for a new owner, a store page in tabs, and the fixes from the walk-through

- Status: accepted
- Date: 2026-12-28
- Feature: none new; usability fixes found by walking through the panel as a bakery owner, a provider, an admin and a reseller

## Context

A walk-through on the test VM followed four people: a business owner ordering hosting and putting up a site and a mailbox, the
provider selling it, the server's admin, and a reseller. Everything worked, but the owner had to hunt for things:

- nothing on the home page said where to start;
- the App installer and WordPress sat under Advanced;
- the order form said "the domain must already point its name servers here" without saying which ones;
- the name servers were only on the DNS zone page;
- the invoice showed the provider's bank text, which in the test said "reference: your username", and then the order's own
  reference, so there were two different references;
- the Domains page put error pages, hotlinking, HSTS, caching and PHP right under the domain list.

The provider's Store and billing page was one page about 8,500 px long, with an orders list that never split into pages. Its
introduction was out of date: it said "pays at Stripe", "once, monthly or yearly", "three days after" and "registered by hand". The
reseller's version said domains can be sold in one paragraph and that they cannot in the next.

The walk-through also found that an installed Dolibarr kept `"\n";` as its version.

## Decision

- **Getting started.** A customer's home page starts with three steps: point the domain here (with the name servers and the
  address), put the website up (the App installer, or Files), and make an email address (a mailbox, then webmail or the phone).
  - The steps for apps, files and mail show only when the package has those features.
  - A step is ticked when an app is installed or a mailbox exists.
  - Hide removes the box for good in that browser.
- **Website tools.** The App installer and WordPress tiles move from Advanced to "Domains and websites", right after Add a domain.
- **Where to point a domain.**
  - The Domains page has a "Point your domain here" card under the domain list, and Getting started uses the same text. Both
    read the account's zone for the primary domain: its name servers, and the addresses of its `@` A and AAAA records for owners
    who keep their DNS elsewhere. Without a zone here (no DNS feature) the card is not shown.
  - The public store's `GET /store/plans` gains `pointing`: the name servers every zone gets (empty when the server names none
    and each zone uses its own ns1 and ns2) and the server's IPv4 and IPv6 addresses. The order form shows them. When there is
    nothing to show, it says the control panel will show it after the order.
- **One payment reference.** The invoice shows the order's reference on its own line, in a monospace box that is easy to copy,
  with "use exactly this". The bank text's placeholder tells the provider not to put a reference in it.
- **Domains page.** Web settings, the maintenance page, preview, environment variables, the custom directives, PHP, PHP
  extensions and protected folders are behind a "More settings" button. A link to one of those settings opens them: the tiles
  link with `#web`, `#php` and so on.
- **Store and billing in tabs.**
  - The tabs are Orders (the summary and the orders), Packages and prices (with add-ons, coupons and affiliates), Renewing
    accounts, Domains, Reports and Settings (Stripe, tax, invoicing, bank, PayPal, registrar).
  - A reseller has no Domains or Reports tab, as before.
  - The tab is kept in the address's `#`.
  - The orders list has a search (email, username, domain, package, order id) and pages of 25. Both run in the browser over the
    newest 500 orders the API returns; this is marked as a shortcut until stores outgrow it.
- **The introduction.**
  - It now says what the store does: the periods (once up to every three years), the ways to pay that are set up, that a bank
    transfer is marked paid by hand, that renewals are invoiced when the paid time runs out or the days before it that were set,
    and the grace days set under Settings.
  - The domain sentence is shown only in the admins' store: a paid domain is registered at the registrar when one is set,
    otherwise by hand.
  - The reseller's text says coupons, add-ons, affiliates and domain sales are only in the server's own store.
- **App versions.**
  - The agent's log of a recipe step starts with the command line (`$ php -r ...`). The version was the last word of all the
    output, so a version command that printed nothing gave the end of its own source.
  - The version is now the last word of the output after that line, and only when it looks like a version: digits, then a dot
    or a dash, then more (`24.0.4`, `6.2.2-rc1`, `2026-07-14d`).
  - Dolibarr 24 keeps its version in `version.inc.php` (`DOL_MAJOR_VERSION` and `DOL_MINOR_VERSION`), so its version check now
    includes that file and prints `DOL_VERSION`.

## Consequences

- A new owner sees on the first page what to set at their registrar and where to start.
- An install that already stored a wrong version keeps it until its next update or copy, which reads the version again.
- The orders search does not see orders older than the newest 500.
- Other text the walk-through noticed is not changed here: the country field wants a two-letter code, and the "Other periods"
  prices have no Save of their own.
