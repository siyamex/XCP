# ADR-0141: Selling domains, registered by hand

- Status: accepted
- Date: 2026-12-16
- Feature: ADM-DEV-05, after ADR-0140

## Context

The request included buying a domain on the store. A registrar API (Namecheap, ResellerClub, Enom, ...) was asked about several times and has not been
named; building one connector blind, with no account to test it, would be a guess. What can be done without any registrar account is the half the customer
sees: search, price, pay.

## Decision

- **Search is real**: `GET /store/domains/search` asks the public **RDAP** registries (found through IANA's bootstrap list, cached a day): 404 means free,
  200 taken, anything else "could not check" (`available: null`, and then it is never sold). Only an https server named by a host is used; addresses, `localhost`,
  `.local` and `.internal` are refused. Only names directly under their ending (`example.com`, `example.co.uk`) can be bought.
- **Prices**: the admin sets a price for one year per ending (`domain_prices`, `PUT /billing/domain-prices/{tld}`; the ending must be a real ICANN public
  suffix). Only those endings are sold. Up to 10 years in one order.
- **Ordering** (`POST /store/domain-orders`) is a new order kind `domain` (the `orders` table was rebuilt for its CHECK) paid through the same Stripe Checkout,
  signed webhook, receipts, refunds and tax as hosting. It checks availability again, refuses a name someone is already buying (an open order for it in the last
  hour, or a paid one), and shares the per-address rate limit.
- **Registration is manual**: after the payment the order stays `paid`, the customer gets "payment received, we are registering it", and the admin page shows
  **Mark registered** on it. The admin registers the name at their own registrar, then presses it; the order turns active and the customer gets "your domain is
  registered".

## Not done (said plainly)

- **No registrar integration**: nothing registers the domain by itself, no WHOIS contact data is collected, no transfer, no renewal of the domain (a domain bought
  for 2 years is not renewed by the store), no nameserver setup, no EPP codes, no privacy options.
- The check can be wrong in the gap between asking and registering (someone else registers it meanwhile); the admin must refund that order (ADR-0134).
- Premium names and per-name pricing are not known: a name at a registry's premium price is sold at the flat ending price.
- A single flat price per ending, one currency each.
- Tested against a fake RDAP server and the real RDAP on a laptop (a free and a taken name); the payment and registration flow with the fake Stripe. Not
  tested with a real registrar, because there is none.
