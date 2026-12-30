# ADR-0255: Billable items, and charging for extra traffic

Status: accepted (2026-12-30)

## Decision

- An admin or reseller can add an amount to a customer's next invoice, such as an hour of work. The next renewal in the same currency takes it. What no renewal took is invoiced on its own after the month ends, or at once with a button.
- Cancelling the invoice gives its items back.
- A price of a package can have an amount per GB of traffic over the package's monthly limit. Each started GB counts, once per account and month, in the first ten days of the next month.
- Only whole months after the amount was set or raised are charged, so nobody pays for traffic from before they could know the price. The store page shows it.
- Disk space is not charged: its limit is hard, so nobody goes over it.
