# ADR-0258: Ask again for a certificate that is not found yet

Status: accepted (2026-12-31)

## Context

On a real server, Let's Encrypt finished an order and then answered the
download with 404 "Certificate not found". AutoSSL gave up until its next run,
and the issued certificate was lost, though it counts against the CA's limits.

## Decision

A 404 on the download is retried: five times, three seconds apart, at the same
address. Any other error fails at once, as before.

## Consequences

A brief delay at the CA no longer costs a day or a second certificate.
