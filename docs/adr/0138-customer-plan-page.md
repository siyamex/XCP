# ADR-0138: The customer's own plan page

- Status: accepted
- Date: 2026-12-16
- Feature: ADM-DEV-05, after ADR-0137 (the store); a customer-side counterpart to the admin page

## Decision

A signed-in customer (role user, not a sub-user) gets **My plan** under Security: `GET /me/billing` returns their subscription (price, cycle, paid-until,
suspended or not) and their paid orders as receipts (newest first, 100 at most); `POST /me/billing/renew` opens the Stripe checkout for the next
period with no username or email to type (they are signed in). The receipt link opens the public receipt page for that order. Same rules as the public
renewal: only the signed webhook adds the period, the rate limit applies, a free renewing package renews on request. An account that was made by
hand has no subscription and no receipts and the page says so. A suspended customer cannot sign in, so the public renewal form (ADR-0128) remains
their way back.

## Not done

- No change of package or cycle, no cancel button, no invoice list with tax detail beyond the receipt page.
- Unit-tested (own data only, another account sees nothing, sub-users, admins and anonymous refused, a renewal adds a receipt) and seen in a browser
  on the laptop panel as the customer made by a test order. Not run in the VM e2e.
