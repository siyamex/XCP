# ADR-0177: Domain registrars, and yearly domain renewals

- Status: accepted
- Date: 2026-12-22
- Feature: TODO-whmcs-parity A14

## Context

The store sold domains (ADR-0141), but the admin registered each one by hand and marked the order done. Nothing recorded when a domain
ended, so nothing raised its renewal invoice.

## Decision

- **Registrations.** A `domain_registrations` table keeps each domain sold: the holder's email and details, the registrar (`''` when
  registered by hand), and when it ends. A domain order now keeps its years and the holder (`buyer`). When a domain order is done, the
  domain is recorded until now plus its years. When a renewal is done, its years are added to the old end, even if it was paid late.
- **A registrar interface** (`Register`, `Renew`) with one module, **Namecheap**:
  - Its XML API is called with a POST body, so the API key never appears in an address that could be logged.
  - The key is sealed in the billing settings like the Stripe and PayPal secrets.
  - Namecheap needs the server's IPv4 address on its allow list.
  - It has a sandbox, which the settings can switch to.
  - The same holder details are sent as registrant, admin, tech and billing contact.
- **On payment:**
  - With a registrar set, the job registers a domain order or renews a renewal there, and the order turns active.
  - If the registrar refuses, the order needs attention with the registrar's words and is not retried by itself, because the registrar may
    have acted anyway. The admin checks at the registrar, then marks it done or retries.
  - With no registrar, it works as before: the admin registers by hand and marks it done. "Mark registered" now also covers renewals and
    orders that need attention.
- **The holder must be complete with a registrar.** A domain order then needs a name, address, city, postcode, country and a phone in
  the registrars' form `+1.5555551234`. These are checked before payment, so a paid order is not refused later for a missing field.
- **Renewal invoices.** The daily run (the hosting renewals job) raises a domain's renewal invoice 30 days before it ends, for a year at
  the ending's current price, due on the end day. It is raised once per period: an invoice due on that day already exists, or one is
  still open. The fixed 30 days keep enough room before a name is lost, whatever the hosting invoice setting is. Tax and credit apply as
  on any invoice. A domain past its end is marked expired.
- The admin's billing page lists the domains sold, soonest ending first.

## Consequences

- Unit tests cover:
  - the settings checks, and that the key is kept when the field is left empty;
  - the holder check;
  - the exact Namecheap form for a registration and a renewal (against a fake server);
  - one renewal invoice per period, and the end moving by a year;
  - expiry;
  - a refusal leaving the order needing attention, which the admin then marks done.
- Not tried against Namecheap's sandbox: that needs an account and an allowed IP. The user has to try it (TODO C).
- Not done: transfers, name server changes and WHOIS privacy at the registrar; other registrars; a customer's own list of their domains.
