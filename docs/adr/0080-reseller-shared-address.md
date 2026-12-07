# ADR-0080: A reseller's shared address

- Status: accepted
- Date: 2026-12-07
- Feature: RSL-IP-02 (a reseller chooses their main shared IP from the delegated pool)

## Context

An admin can delegate extra addresses to a reseller (ADM-RSL-04) and the reseller
can dedicate one to a single customer (RSL-IP-01). A hosting company that
resells wants the reverse for most customers: all of their customers' sites on
the reseller's own address, so that reputation, blocklists and abuse reports
land on the reseller and not on the server's main address.

## Decision

- **A flag on the delegated address**: `server_ips.main_for` names the reseller
  whose shared address it is; at most one per reseller and family (a unique
  index). It stays delegated to that reseller, and has no account: a shared
  address is not dedicated.
- **What it changes**: the address records of the websites (the domain and its
  `www`) of every customer of that reseller that has no dedicated address of
  that family. The records move from the old shared address (the server's main
  address, or the reseller's previous choice) to the new one in the same
  transaction, in the same way dedicated addresses move records, and the zones
  are applied again. New domains and a reset of a zone start from it
  (`AccountWebIPs`: dedicated addresses, then the reseller's shared ones for the
  families without one). Mail records keep the server's address: mail is sent
  from there and SPF says so.
- **Dedicated addresses still win**; freeing a dedicated address returns the
  site to the reseller's shared address, not the server's.
- **No web server change.** Sites are name-based and Apache listens on every
  address, so only DNS moves.
- **Who**: a reseller for themselves, an admin for any reseller
  (`reseller_id`), from the addresses delegated to that reseller, on the server
  now, not dedicated. An empty choice goes back to the server's address.
- **Guards**: an address that is a reseller's shared address cannot be taken
  back from the reseller (409) or removed from the pool until another is
  chosen, so no records are left pointing to an address the reseller does not
  have.

## Consequences

- The customers' own mail, API and panel addresses are unchanged.
- Records the customer added for other names, or pointed elsewhere, stay: only
  records that held the old shared address move.
- Not done: moving only some of the reseller's customers, and a reseller's own
  address for outgoing mail (ADM-IP-06 is the per-IP mail binding).
