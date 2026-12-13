# ADR-0103: Uptime checks

- Status: accepted
- Date: 2026-12-13
- Feature: USR-STAT-06 (uptime / site quality check of the customer's own sites, with alerts)

## Context

A customer wants to know that a site is down before a visitor tells them. The panel already
sends notices by email (ADR-0033) and has a minutely worker, so a check can run from the
server itself, without a third-party service.

## Decision

- **A check is one page of one of the account's domains** (`uptime_checks`: domain, path,
  on/off, state, failures in a row, last look). One check per domain, at most five per account,
  no wildcard names. Needs the `uptime` feature (group stats; on in the default feature list,
  off for lists made earlier until the admin adds it).
- **A job every minute** (`uptime.run`) fetches every enabled check of an active account, up to
  eight at a time, with a GET and a ten-second limit. The page is fetched over https when the
  domain has a certificate (AutoSSL status ok), else http. Up is any answer below 500 (a
  redirect, a 404 and a login wall mean the web server answers); a 5xx, a refused connection,
  a timeout, a certificate that does not verify and a name that does not resolve are down.
- **State**: `unknown` until the first look, then `up` or `down`. A page is `down` after
  two failed looks in a row, and `up` again at the first good look. Only those two changes send
  mail: `site_down` (name, url, since, what was seen) and `site_up` (how long it was down), both
  new notice kinds the admin and resellers can edit like the others, and both stopped by the
  notices master switch. A page that stays down sends nothing more. Changing the path or
  switching a check off starts it over (state unknown, no failures counted).
- **Looks are kept for a week** (`uptime_samples`, pruned hourly), which gives the share of good looks
  over a day and a week, the mean answer time and a strip of the last looks in the customer's
  Statistics page. "Check now" fetches at once and counts like a scheduled look.
- **The fetcher cannot be used to reach the server's inner network.** A customer controls
  the DNS of its domain, so the connection is checked in the dialer, for every address and
  for every redirect (at most three): only public addresses and the server's own addresses are
  connected to; loopback, private, link-local, shared (100.64/10), documentation, multicast,
  reserved and unique-local ranges are refused with "not a public address". The answer's
  body is never read or returned.

## Consequences

- A server behind NAT that cannot reach its own public address (no hairpin) sees its sites as
  down; there the domain must resolve to an address of the server itself (split DNS or a hosts entry).
- One look a minute per page is a few hundred small requests an hour for each active account that uses it; the
  limit of five bounds it.
- Mail is sent from the panel's own notice queue, so a down mail server delays the notice but
  never the look.
- Not done: other regions as vantage points, keyword checks, TCP/ping checks, paging through
  Slack or webhooks (those belong to the admin's alerts, ADR-0044), and a history page for the incidents.
