# ADR-0153: Amazon Route 53 as an external DNS provider

- Status: accepted
- Date: 2026-12-17
- Feature: ADM-DNS-08 (external DNS providers), after ADR-0107 (Cloudflare)

## Decision

Route 53 joins Cloudflare as a provider the panel mirrors its zones to. The admin adds it with a token `ACCESSKEYID:SECRETKEY` of an IAM user that may list and change hosted
zones (sealed like the Cloudflare token). The panel signs its calls with **AWS Signature Version 4** (written here, no SDK; checked against AWS's own published test vector) and speaks
the Route 53 REST/XML API at the fixed address `route53.amazonaws.com`. It finds the public hosted zone of the name or makes one (and shows the name servers to point the domain at).

**The hard part is ownership.** ADR-0107 promises that only records the panel made are ever changed, and Cloudflare lets the panel mark them with a comment. Route 53 has no comment
on a record. The panel's record sets are therefore made as **weighted record sets with the set identifier `xcp-managed`** (one member, weight 1: it answers exactly like a plain
record). Anything without that identifier is not the panel's:

- it is listed so the diff counts it, and **never changed or deleted**;
- a record of the panel for a name and type where the zone has its **own plain record set is refused** with an error naming it (Route 53 does not allow a weighted and a plain set
  side by side), so one clash makes that zone's sync fail visibly instead of overwriting;
- the zone's own apex NS set (made by Route 53) is left alone: the panel's NS records at the apex are not pushed.

Route 53 has no per-record ids and a TTL per record set, so a record's id is `name|type|value`; adding or removing one value of a set rewrites the set (an UPSERT of all its values;
the last value removed deletes the set, described exactly as Route 53 requires). TXT values are split in strings of 255 bytes as Route 53 wants, and read back joined.

## Not done / limits

- One TTL per record set: two records of the same name and type with different TTLs in the panel are written with the TTL of the last one, and the diff may keep updating them.
- Only the types the panel pushes everywhere (A, AAAA, CNAME, MX, NS, SRV, TXT, CAA); no alias records, no private zones, no DNSSEC at Route 53.
- Every change reads the zone's record sets first (a page of 300 at a time): a zone of thousands of records syncs slowly.
- Tested against a fake Route 53 that checks every request's signature (record sets with several values, the foreign record untouched, a clash refused, pagination, delete rules, a wildcard's
  escaped name, long TXT). **Never run against Amazon**, so IAM permissions, rate limits and Route 53's own quirks are untried.
