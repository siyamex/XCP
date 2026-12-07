# ADR-0081: A reseller's own zone template

- Status: accepted
- Date: 2026-12-07
- Feature: RSL-DNS-03 (own zone template override for their customers' new accounts)

## Context

The server's zone template (ADM-DNS-02) gives every new domain the same
records: addresses, `www`, mail, an SPF and a DMARC record. A reseller who sells
a hosting plan with different mail (a hosted filter, another MX), or another SPF
policy, had to change each new customer's zone by hand.

## Decision

- **One optional template per reseller**, stored as a setting
  (`dns.template.<reseller id>`), in the same record form as the server's
  (name, type, content with `{domain}`, `{ip4}`, `{ip6}`). No records stored
  means the server's template applies, so removing it is an explicit action
  (`PUT` with no records).
- **Where it applies**: the zone of a new domain of a customer of that reseller
  (read inside the transaction that makes the account, as the account may not be
  committed yet), and a customer's "reset the zone to the template". It does not
  change zones that exist. The admin's own customers keep the server's template.
- **The same checks as the server's template** (at most 100 records, the
  placeholders filled, a valid zone, every record valid for its type), through
  the same function; and **NS and SOA records are refused**, since the server
  gives those (the name servers are the server's, and a customer's zone cannot
  be pointed away from them by a reseller's template).
- **The addresses** `{ip4}` and `{ip6}` are the ones the customer's websites
  use: a dedicated address, else the reseller's shared address (ADR-0080), else
  the server's.
- **Who**: a reseller for themselves (`GET`/`PUT /reseller/dns-template`);
  admins and customers are refused. The page shows the server's template to
  start from.

## Consequences

- A reseller's template that has no MX gives customers' zones no mail routing:
  that is their choice; the mail records of the panel's own mail (DKIM) are added
  separately when mail is set up.
- Not done: a template per package, and changing the zones that exist (the
  customer's reset does that, one zone at a time).
