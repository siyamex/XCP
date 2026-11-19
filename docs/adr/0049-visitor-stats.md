# ADR-0049: Visitor reports are GoAccess pages made on demand by the agent and served sandboxed

- Status: accepted
- Date: 2026-11-19
- Feature: USR-STAT-02 (visitor statistics, GoAccess HTML reports)

## Context

The accounts' access logs (ADR-0012, `vhost_combined`) hold the visits;
logrotate keeps about two weeks of them, compressed after the first day.
They are `root:adm` and hold every account's sites. GoAccess turns combined
logs into a single HTML page, with its own scripts, that shows what
visitors sent (URLs, referrers, user agents).

## Decision

- **Made on demand by the agent** (`VisitorReport`): GoAccess
  (`/usr/bin/goaccess`, installed by xcp-install, on the agent's command
  allow-list) reads the lines the agent writes to it:
  - the account's own access log and its rotated copies, oldest first,
    gzipped ones unpacked, links not followed;
  - only the chosen domain's lines (the `%v:` prefix) or all of the
    account's;
  - only the chosen period (1 to 31 days).
  - Bounds: 2 GiB of log at most, 2 minutes, and a 24 MiB report.
  - GoAccess gets no file names and keeps nothing on disk.
- **The panel** checks access as for usage (admins for admin-owned
  accounts, customers for their own with the `stats` feature), accepts only
  the account's own domains, and keeps each report ten minutes in memory
  (`fresh=1` makes it again). The report comes back over gRPC with a raised
  receive limit for this one call.
- **Served sandboxed:** `GET /accounts/{id}/stats/visitors` answers with a
  CSP of its own:
  - `sandbox allow-scripts`: an opaque origin, so no panel cookies, no API,
    no forms, popups or navigation of the panel;
  - `default-src 'none'`, so no network at all, and images and fonts only
    as `data:`;
  - inline scripts and `eval` (GoAccess's templates need it);
  - `frame-ancestors 'self'` and `X-Frame-Options: SAMEORIGIN`.
  - The Usage and logs page shows it in an `<iframe sandbox="allow-scripts">`.
  - Even a script that got through GoAccess's escaping from a visitor's
    user agent could reach nothing.

## Consequences

- A report on a busy site takes a few seconds the first time; it is a
  snapshot, not live (GoAccess's real-time WebSocket mode is not used).
- Reports cover what the logs still hold, about two weeks; longer history
  would need GoAccess's on-disk database per account (not done).
- GoAccess's icon font is not loaded (CSP), so a few icons fall back to
  text.
