# ADR-0263: Custom name servers

Status: accepted (2026-12-31)

## Context

The server had one list of name servers for every domain. With no list, each
zone named `ns1` and `ns2` of its own domain, but the zone held no address for
these names, so a domain delegated to them could not be found. Resellers could
not give customers name servers under their own brand (RSL-DNS-02).

## Decision

- A zone always serves A and AAAA records for the name servers whose names are
  inside it, with this server's addresses. Records the owner added win.
- A domain can use `ns1` and `ns2` of itself (`dns_zones.own_ns`; the zone's
  Nameservers tab).
- A reseller can set name servers for all their customers' domains. Their order
  form shows them too.
- The order is: the domain's own, the reseller's, the server's.
- The panel shows the address each name needs, whether the internet has it, and
  what to do at the registrar.

## Consequences

- The names must still be registered once, as child name servers at the
  registrar or as A records where the domain has its DNS. The panel cannot do
  that.
- Custom names leave out the names of DNS secondaries (ADR-0108), which would
  show whose server it is. Whoever wants a second server adds its name.
- Both names lead to one server. A few registries ask for two addresses.
