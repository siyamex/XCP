# ADR-0079: Disk and traffic history per account

- Status: accepted
- Date: 2026-12-07
- Feature: RSL-USE-02 (bandwidth and disk history per customer)

## Context

The usage list (RSL-ACC-08) shows an account's disk now and this month's
traffic. A reseller deciding whether a customer needs a bigger plan, or why a
site's disk jumped, needs the days before: the list forgets them.

## Decision

- **Traffic** is already kept by day (the log reader's table `usage_bandwidth`); the
  history only reads it.
- **Disk** is new: table `usage_disk` (account, UTC day, bytes), one row per day.
  The agent already measures every home every few minutes; a job `resources.disk`
  copies the figures into today's row every hour at minute 11, so the last
  figure of the day is the one that stays, and removes rows older than 400 days.
  Figures the agent marks partial (a measure that did not finish) are not
  recorded. "Read now" on the resource page (`POST /server/resources/sample`)
  records it as well, which is how a test or an admin gets today's row at once.
  A day without a row is shown as no measure (null), never as zero.
- **API**: `GET /accounts/{id}/usage-history?days=` (default 30, 1 to 366)
  returns every day of the period, oldest first, with disk and the web, mail and
  FTP traffic, and the package's disk and monthly traffic limits for the chart.
- **Who**: admins; the account's own reseller for their customers (another
  reseller's customer is "not found"); the account itself and its sub-users with
  the stats area, if the package has the statistics feature, like the resource
  use of ADR-0073.
- **Pages**: a card on the account's page for admins and resellers, and on the
  customer's resource use page.

## Consequences

- History starts when the job first runs after an upgrade: earlier days stay
  empty for disk (traffic has its own history). A server that is off at minute 11
  misses an hour, not a day.
- The table is the server's measurement, not the account's data: it is not in
  an account's backup or export.
- Not done: monthly roll-ups beyond 400 days, e-mail alerts when a customer
  nears a limit (the alerts could use the same figures), and per-domain
  disk.
