# ADR-0268: Login blocking works with the firewall off

Status: accepted (2026-12-31)
Amends: ADR-0017, ADR-0166

## Context

Failed logins were counted only while the firewall was on, and a new server
starts with it off. The settings page showed the protection as on. A server
could be guessed at all day without one address being banned.

## Decision

- Failed logins are counted, and addresses banned, whenever the protection
  itself is on. It is on by default.
- With the firewall off the agent loads the bans alone: loopback and the allow
  list are let in, banned addresses are dropped, nothing else is touched. The
  table goes when there are no bans and no port 25 rule. Nodes do the same.
- These are never banned by the count: Cloudflare's networks (a site behind it
  is seen from them, so a ban would shut out everybody), and an address an
  admin signed in to the panel from in the last 30 days. An admin can still
  ban them by hand.
- xcp-api queues one apply when it starts, so an upgrade takes effect without
  a change in the settings.

## Consequences

- A customer who gets a password wrong 10 times in 10 minutes is shut out for
  an hour, from every service. An admin can lift the ban.
- Cloudflare's list is fixed in the code.
