# ADR-0108: DNS cluster (secondary servers)

- Status: accepted
- Date: 2026-12-13
- Feature: ADM-DNS-06 (DNS cluster: remote PowerDNS/BIND secondaries; sync status). Secondaries only; other XCP nodes as peers are not done.

## Context

A host wants more than one server to answer for its zones, for resilience and reach. The panel's PowerDNS
holds every zone; a second server should copy it without a second place to edit.

## Decision

- **This server is the primary, the secondaries pull.** The admin lists secondary servers by address (IPv4 or IPv6,
  up to eight). Every zone is then a PowerDNS **Master** zone with the metadata `ALSO-NOTIFY` and `ALLOW-AXFR-FROM` set
  to those addresses, so PowerDNS sends a NOTIFY on every change and lets exactly those addresses transfer the zone
  (AXFR/IXFR). With no secondary the zone is **Native** and carries no such metadata, as before.
  PowerDNS runs with `primary=yes` so it may do this; a Native zone does neither.
- **The zones follow the list.** Adding, changing, switching off or removing a secondary queues every zone to be applied again
  (jobs, as for a change of the DNS settings); the agent reads the zone's kind and metadata back and changes only what
  differs, and asks PowerDNS to notify when the records or the list changed. A zone made later gets the same.
- **A secondary's name server name** (optional, like `ns3.example.net`) joins the NS records of every zone, after the server's
  own names and up to the 13 a zone may have. It is read with the DNS settings and never saved with them, so removing the
  secondary removes the name. The registrar needs glue for a name under a domain served here.
- **Sync status.** For each served zone (up to 300, a few at a time, four seconds each) the panel asks this server's own DNS and the
  secondary for the SOA serial. The same serial is in sync; otherwise the zone is `behind`, `missing` (the secondary answers
  without an SOA: REFUSED, NXDOMAIN, SERVFAIL) or `unreachable`. Up to fifty are listed.
- **Admin only, under `/server/`**, so a staff login with the DNS area does not reach it. Addresses may not be loopback,
  unspecified, multicast, link-local or this server's own.

## Consequences

- The secondary must be set up by hand (the page shows the PowerDNS and BIND lines): it has to be a secondary of each
  zone and accept NOTIFY from this server. A zone transfer is not authenticated by key (TSIG), only by address; keep the
  secondaries' addresses fixed and the DNS port closed to others for AXFR where possible.
- A zone made while the secondary is down is picked up at its next refresh or NOTIFY.
- DNSSEC zones transfer signed data only if the secondary receives the keys' signatures through AXFR (PowerDNS
  signs on the fly and serves signed answers in a transfer to an allowed address); a BIND secondary then serves them as they are.
- Not done: other XCP nodes as peers (with their own customers), TSIG keys for transfers, a secondary that
  is the only server for a zone, and a per-zone choice of secondaries.
