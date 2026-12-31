# ADR-0261: Free subdomains with packages

Status: accepted (2026-12-31)

## Context

A visitor without a domain could not order: the store asked for one. Hosting
providers commonly give a free name below a domain of their own.

## Decision

- An admin lists the domains to offer (Billing, Domains). For each one the
  panel checks that a made-up name below it leads to this server, and shows the
  `*` DNS record to add when it does not.
- The store, the home page and a customer's Domains page search a name in all
  of them (`GET /store/subdomains`, 60 searches in 10 minutes per address).
  The store carries the chosen name into the order of any package.
- Names that would look like the provider's own service (`www`, `mail`,
  `panel`, `login` and others), names in use, and names that already have their
  own DNS record are refused.
- An offered name needs no proof of ownership. Every other name still does.
- The DNS zone stays the provider's; a customer gets a website, not records.

## Consequences

- Each name gets its own certificate. Let's Encrypt gives about 50 new ones a
  week for one registered domain, so a busy provider needs more than one.
- A customer's site shares the parent domain with the others and could set
  cookies for it. The panel advises offering a domain other than its own.
