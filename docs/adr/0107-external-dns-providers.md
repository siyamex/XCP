# ADR-0107: External DNS providers (Cloudflare)

- Status: accepted
- Date: 2026-12-13
- Feature: ADM-DNS-08 (external DNS providers as zone backends). Cloudflare, as a mirror. Route 53 and the other providers are not done.

## Context

A host may want a zone to be served by a provider such as Cloudflare (anycast, DDoS protection) while the
customer still edits records in this panel. The panel's own PowerDNS must keep working: the records here
stay the single source of truth.

## Decision

- **A mirror, not a replacement.** An admin adds a provider (a Cloudflare API token, optionally the account id) and
  keeps chosen zones at it. This server keeps serving the zone; the same records are pushed to the provider after
  every change (a hook after the zone is applied) and every fifteen minutes (so a record changed there by hand
  is put back). Where the registrar's name servers point (here or at the provider) is the admin's choice; the page shows
  the provider's name servers for the zone.
- **Only our own records are touched.** Records the panel makes at the provider carry the comment `managed by XCP`.
  Changes and removals apply only to those. A record at the provider that matches one of ours by type, name and value
  is adopted (marked, its proxy setting kept); any other record made by hand is left alone and counted ("extra").
  Removing a record in the panel removes ours at the provider; detaching a zone leaves our records there unless
  "remove the records this panel made" is asked for.
- **What is pushed.** A, AAAA, CNAME, MX, NS, SRV, TXT and CAA, in the provider's own form (MX priority apart, SRV and CAA
  as data, TXT as plain text, TTLs under 60 s as "automatic"). HTTPS, SVCB and TLSA stay on this server only and are counted as skipped.
  Records are compared by type, name and value, not by id, so the form a provider writes (quoted text, a trailing dot, upper case) does not
  cause churn.
- **A zone the provider lacks.** It must exist there (add it, then delegate); with the provider's account id the panel adds it.
- **Tokens** are sealed at rest, never returned, kept out of the audit log and of every error, and go only to Cloudflare's fixed address
  (no redirect is followed). The routes are admin-only under `/server/`, so a staff login with the DNS area does not reach them.
- **Failures are kept.** A failed push stores its reason with the zone ("Cloudflare refused the token", "could not be reached"); a refused
  token stops retrying, other failures retry with backoff. "Test the token" checks the token and that it can read zones.

## Consequences

- Records are pushed only after the panel applied the zone; a change that leaves the zone as it was still pushes (cheap, nothing changes).
- The provider's limits apply (record count, rate limits: a 429 is retried later).
- DNSSEC is not mirrored: the provider signs, or not, on its own.
- Not done: Route 53 and other providers (the backend interface is ready for them), serving only from the provider (no local
  PowerDNS), per-reseller providers, and pulling records in from the provider.
