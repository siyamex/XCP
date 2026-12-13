# ADR-0105: Webhooks for the events of a reseller's accounts

- Status: accepted
- Date: 2026-12-13
- Feature: RSL-DEV-02 (webhooks for events in a reseller's accounts: created, suspended, quota reached)

## Context

A reseller who bills customers from another system wants to hear that an account was made, suspended or
removed, or that it ran out of disk or traffic, without polling the API. The admin has the same need for
its own accounts. The panel already sends alert webhooks (ADR-0044) to an address only the admin can set;
here the address comes from a reseller, so it is not trusted.

## Decision

- **Who and what.** An admin or a reseller has up to ten webhooks, each with an address, the events it
  wants and an on/off switch. A webhook gets the events of the accounts its owner owns: a reseller's
  webhooks the reseller's customers', the admin's the admin's own accounts. Another owner's accounts never
  reach it. Customers have no access.
- **Events**: `account.created` (when it becomes active), `account.suspended` (with the reason),
  `account.unsuspended`, `account.terminated` (after the Linux user and the account are gone), `quota.disk`
  and `quota.traffic` (with `level` warning or full, the use, the limit and the percent), and `test`.
  The payload is JSON: `id`, `event`, `created_at`, `account` (id, username, domain, email, status, package,
  owner) and `data`. No password or secret is ever in it.
- **Signing.** Each webhook has a secret (`whsec_` and 64 hex digits), made by the panel, shown once when
  it is made or rotated, and kept sealed. Each POST carries `X-XCP-Signature: sha256=HMAC-SHA256(secret,
  body)`, `X-XCP-Event` and `X-XCP-Delivery`. The address, not the secret, is shown afterwards.
- **Delivery.** Every event is stored (`webhook_deliveries`) and sent by a job: a 2xx answer is delivery;
  anything else is retried up to six times with the job queue's backoff (about nine minutes in all) and then
  recorded as failed. A webhook whose last 25 events failed for good is switched off; switching it on clears
  the count. The history (status, attempts, the receiver's answer cut to 300 characters) of the last two weeks is
  kept and shown. "Send a test" sends one event at once and returns what came of it.
- **The receiver is not trusted.** The address is checked when saved (http or https, no login in it, no
  localhost, no literal address that is not public) and the connection is checked again for every address
  it is made to, so a name that points inward cannot be used (shared guard `netguard`, also used by uptime
  checks). Redirects are not followed, the answer is read up to 300 bytes, and the time is ten seconds.
- **Quota events** come from an hourly job that applies the warning share of the email notices
  (default 80 %) to disk and monthly traffic, with marks of its own (`hook_*`), so switching the email
  notices off, or an account without an email address, does not silence them. Each level is told once; disk
  again after it fell below the warning share, traffic once a month.

## Consequences

- A receiver on the same host or a private network cannot be used (by design); it must be reachable
  from the internet.
- Delivery is at least once: a receiver should use `X-XCP-Delivery` to ignore a repeat.
- Quota events can be up to an hour late, like the email notices.
- Not done: a retry button for failed deliveries, per-webhook custom headers, events for DNS, mail
  and backups, and payload versions.
