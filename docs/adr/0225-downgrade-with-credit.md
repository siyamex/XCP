# ADR-0225: Moving to a smaller package now, with credit for the rest of the period

- Status: accepted
- Date: 2026-12-29
- Feature: M2 downgrades (P1)

## Context

A customer could move to a bigger package at once, paying the difference for the rest of the period (ADR-0172), but a smaller
one only at the next renewal. Paying for a package they no longer wanted until then, with nothing back, was a reason to ask
for a refund instead.

## Decision

`POST /me/billing/downgrade {package_id}` moves the signed-in customer's renewing account to a package that costs no more, on
the same cycle and currency, now:

- the account is moved first; if it does not fit the package (its disk, its sites), nothing changes and the answer is
  `409 move_failed` with the reason;
- the subscription renews at the new package's price, and a queued choice for the next renewal is cleared;
- the difference in price over the rest of the paid period, with the tax charged on it, is added to the account's credit
  (ADR-0171) with the reason written out; the credit pays the next invoices.

The paid time does not change. My plan shows "Move now" next to a smaller package; "at the next renewal" stays.

## Consequences

- The credit is never paid out as money; a refund stays the admin's decision.
- The rest of the period is prorated by time, as for an upgrade.
