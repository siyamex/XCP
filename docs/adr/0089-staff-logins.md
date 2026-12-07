# ADR-0089: Staff logins

- Status: accepted
- Date: 2026-12-07
- Feature: ADM-RSL-07 (additional admins with limited admin ACLs, for example support staff)

## Context

Every admin could do everything: open a root terminal, change the firewall,
terminate accounts, sign in as any customer. A host that hires support people
or a junior operator had to choose between sharing the one admin login and
giving away the server.

## Decision

- **A staff login is an admin login with a list of areas** (`logins.staff_areas`,
  a JSON list; NULL for a full admin). It signs in, has two-factor sign-in and
  tokens like any admin, and the services see a normal admin, so none of them
  needs to know about staff. It is not a sub-user (those are customers'
  helpers, with a different role and list).
- **Five areas**: *accounts* (the support desk: list, create, see and change
  customers, suspend and unsuspend, set passwords, help with sign-in, notes,
  packages and feature lists to choose from), *dns* (the zones and the server's
  DNS check), *mail* (queue, track delivery, holds, statistics, troubleshooter,
  the permission repair), *databases* (MariaDB connections, ending slow
  queries, the slow log, the map and the settings to read) and *monitoring*
  (status, metrics, services, jobs, alerts, the audit log, backups report: **reading
  only**).
- **Closed by default.** The router decides for every request whether the route
  is in one of the login's areas; a route that is in none is refused. A table
  of exact routes (method and path) names what each area opens, plus the DNS
  zones as one family. New admin routes are therefore closed to staff until they
  are added there on purpose. Never opened to staff, by any area: terminating,
  impersonating, moving or bulk changes of accounts, customers' files and
  terminals, resellers, the server's settings, firewall, SSL, backups and
  restores, updates and reboot, the root terminal and keys, MariaDB's root
  password and remote access, the mail server's own settings, DNS settings and
  bulk changes, staff itself, and the global search. A test lists the routes and
  fails if one of those is ever opened, if an area names a route that does not
  exist, or if an area opens a route that is not an admin's.
- **Only a full admin manages staff** (`/staff`), not staff: a staff login
  cannot make staff or give itself more areas. Changes of areas take effect at
  once (the login is read on each request). A new password, a reset of
  two-factor sign-in or deactivating ends its sessions; a new login must change
  its password first. Everything is audited with the actor.
- **A staff login sees its own jobs only**, like a sub-user.
- **The menu follows the areas** (the page's tiles for pages outside them are
  hidden); the server is what decides.

## Consequences

- The admin's pages that mix areas (the email page has the mail server's
  settings next to the queue) show those cards with a "not allowed" error for
  staff; the buttons are not hidden card by card.
- Not done: read-only variants of the other areas, per-account scoping of staff
  (every customer of the server is visible to the support desk), and staff for
  resellers (a reseller's own helpers are their sub-users).
