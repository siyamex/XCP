# ADR-0140: Changing plan at the next renewal

- Status: accepted
- Date: 2026-12-16
- Feature: ADM-DEV-05, after ADR-0139

## Decision

- A subscription now records the **package** it is on (`subscriptions.package_id`, set when the account is made) and, optionally, the one the customer chose for
  the next renewal (`next_package_id`): `PUT /me/billing/plan` (a signed-in customer; an empty id, or the package it is on, takes the choice back). Only
  packages that are for sale and renew (monthly or yearly) can be chosen.
- **Nothing changes and nothing is charged when it is chosen.** The next renewal (the "Renew now" button or the public renewal form) is charged at the new
  package's price and cycle, and the renewal order carries that package. When the **signed webhook** pays it, the period is added at the new cycle, the
  subscription takes the new package, price and cycle, and **the account is moved to the new package** (`accounts.Update`, keeping its email and PHP
  version). The same rules as every renewal apply (one event once, amount and session checked).
- If the move itself is refused (for example the account's PHP version is not in the new package) the period stays paid, the subscription stays as it is
  priced, and the order gets a note ("Paid and renewed, but the account could not be moved ...") for the admin, who can move the account by hand or
  refund (ADR-0134). If a chosen package stops being for sale before the renewal, the old one is renewed.

## Not done

- **No proration**: leaving a plan early or moving up mid-period neither credits nor charges the difference; the customer who wants the bigger plan now
  waits for the renewal (or the admin changes the account by hand). No downgrade protection either: a customer on more disk than the smaller plan
  allows is not checked against usage (the same as the admin changing a package).
- Subscriptions made before this change have no recorded package, so their first renewal may restate the package they are on.
- Unit-tested with a fake account service (chosen, not moved before payment, charged at the new price, moved with its email and PHP version, a refused move
  noted on the order, take-back, forbidden roles); seen on the laptop panel. Not run in the VM e2e.
