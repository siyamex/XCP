# ADR-0204: PayPal payments, billing emails, sign-in locks and suspensions that are not lost (B7–B11)

- Status: accepted
- Date: 2026-12-28
- Feature: the broken behaviour B7–B11 in docs/audit/BROKEN_FUNCTIONALITY.md

## Context

Five things could be lost or skipped:

- a PayPal payment, when the buyer approved it and never came back to the store (B7);
- a billing email, when the mail server was down (B8);
- a sign-in lock, when xcp-api restarted (B9);
- SSH and cron management on AlmaLinux and Rocky, where the units are `sshd.service` and `crond.service` (B10);
- the rest of a day's billing run, after one account could not be suspended (B11).

## Decision

- **B7: a sweep instead of a webhook.**
  - Every ten minutes a job looks at the unpaid invoices with a PayPal payment started in the last three days.
  - It asks PayPal for each order's state, and captures the orders that are `APPROVED`. That is exactly what the buyer's return
    does.
  - It uses the same `capture-<order>` idempotency key, and the invoice is marked paid only once. A buyer who returns at the same
    moment is charged once.
  - PayPal's webhook would need a public address, a webhook id kept per store, and a call to verify each signature. The sweep needs
    none of them, and works for a panel behind NAT. This is recorded as a `shortcut:` comment: add the webhook if a store ever has
    many open PayPal payments.
- **B8: billing emails go through the job queue.**
  - `notify` writes the email to `billing_emails` (migration 0120) and queues a job in the same transaction.
  - The job sends the email. If sending fails, the job fails, and the queue tries again with its usual back-off, up to 8 times.
  - The last failure marks the email `failed`.
  - Jobs for one address run in order (`LockKey`), so an invoice comes before its reminder.
  - The table is the record of what was sent, to whom and when.
- **B9: sign-in locks are kept in `login_locks`** (migration 0119).
  - Only locks are kept, not each failure: an attack must not become a database write per try.
  - At start, the locks still running are loaded.
  - Writing a lock is best effort. If the write fails, the lock still holds in memory.
  - The limiters of other services (DAV, calendars, the store) stay in memory only.
- **B10: SSH and cron on RHEL.** The RHEL installer links `ssh.service` to `sshd.service` and `cron.service` to `crond.service`. This
  is how `apache2.service` is already linked to `httpd.service`. `systemctl enable` and `disable` get the real names.
- **B11: one failing account no longer stops the run.**
  - The cause of a failed suspension is kept on the subscription (`suspend_error`, migration 0118), and the run goes on.
  - The job's result counts the failures (`suspend_failed`).
  - The alerts raise "unpaid account(s) could not be suspended" until a suspension succeeds.

## Consequences

- Billing emails now go out a moment after the event, not during it. The tests wait for the queue.
- The admin cannot yet see the email log in the panel; it is in the database.
- A failing suspension is tried again by the next daily run.
