# ADR-0221: A limit on API requests

- Status: accepted
- Date: 2026-12-28
- Feature: M15 API rate limiting (P1)

## Context

Sign-in, password reset and two-step codes already had their own limiter. Every other route had none: one
script with a token, or one address calling the public store routes, could send requests as fast as the server answered.

## Decision

Every route handled by `wrap` takes one request from a token bucket after the session or token is checked and before the
handler runs:

- a signed-in login (session or API token) has its own bucket: 600 at once, then 20 a second;
- anything else is counted per client address (the peer address `client(r)` already gives the audit log; the panel is served directly): 300 at
  once, then 5 a second.

Over the limit the answer is 429 with `Retry-After`, through the same error the sign-in limiter uses. Buckets live in
memory; past 100 000 keys, full buckets are dropped.

## Consequences

- The limits are fixed in code; they are well above what the panel's own pages send. A setting can come if a host needs it.
- Counts are per xcp-api process and start again on restart.
