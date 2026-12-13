# ADR-0102: Demo mode

- Status: accepted
- Date: 2026-12-13
- Feature: ADM-ACC-13 (demo mode: a read-only account for showcases)

## Context

A host or reseller that shows the panel to a prospect wants an account that looks
real (real pages, real data) and that the prospect cannot break, fill with content or use
to run programs.

## Decision

- **A flag on the account** (`accounts.demo`), turned on and off by the admin or the account's
  reseller (`PUT /accounts/{id}/demo`, audited), shown as a badge in the account list.
- **Read-only for the account's own logins**: the customer's login, its sub-users and its
  API tokens. The router refuses, before any service runs, every request that is not a
  read (anything but GET and HEAD) with `403 demo_mode`, and also the terminal, which
  is a GET that lets one change things. What still works: reading everything,
  signing out, and the theme and language of the pages. Changing the password, the
  two-factor sign-in, tokens, files, domains, mail, databases, cron, SSH keys,
  backups, the account's own security: all refused, since each is a change.
- **Not stopped**: the admin and the reseller (they use their own sessions and
  the account pages), and someone helping through impersonation (ADR-0024), so the
  demo can be tidied or filled before it is shown. The customer cannot turn demo mode off.
- **Files on disk are not made read-only**: demo mode is about what the panel lets the
  account do. Programs the account already runs (its websites, cron jobs) run as they
  did; an account that must not run anything should have a package without them.

## Consequences

- Each request of a customer's login costs one more small read of the account row.
- A write that goes around the router (a customer's own cron job writing files) is not
  a panel change and is not stopped; the account's package decides what it may run.
- Not done: a banner on the demo's pages, demo accounts that reset to a saved state each
  night, and a read-only FTP/SSH login.
