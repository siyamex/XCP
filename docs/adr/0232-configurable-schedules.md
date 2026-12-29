# ADR-0232: The admin sets when scheduled jobs run

- Status: accepted
- Date: 2026-12-29
- Feature: M11 configurable schedules (P2)

## Context

Every scheduled job (renewals, backups, AutoSSL, rate sync and the rest) ran at run times fixed in the code. A
host whose quiet hours differ, or who wants renewals at another time, could not move them.

## Decision

- The scheduler keeps each job's built-in run times and the ones in force. `Set(kind, spec)` changes them while
  it runs: five cron fields in UTC, `off` to stop the job, or empty for the built-in times.
- The admin's changes are saved in `settings` (`server.schedules`, by job kind) and applied at start-up after
  every job is registered. A saved entry for a job that no longer exists is logged and skipped.
- `GET /server/schedules` and `PUT /server/schedules/{kind}` (admins). The server settings page lists the jobs
  with an editable spec and a button to go back to the built-in times. Each change is audited.

## Consequences

- Stopping a job (`off`) stops its work: renewals stop with billing renewals. The page says so in its help.
- Times are UTC, as before.
