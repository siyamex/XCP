# ADR-0130: Storefront controls: renewing accounts and a rate limit

- Status: accepted
- Date: 2026-12-16
- Feature: ADM-DEV-05, after ADR-0129

## Decision

- **Renewing accounts** (admin page "Store and billing"): the list of subscriptions with price, cycle, paid-until date and state. The admin can
  **move the paid-until date** (`PUT /billing/subscriptions/{account id}`; one year back to ten ahead; a suspended account is switched on again when
  the new date is ahead) or **stop renewing** (`DELETE`): the account stays exactly as it is, is never suspended for non-payment again, and can
  no longer be renewed on the store page. Both are audited.
- **Rate limit** on the public order and renewal forms: 20 requests per client address in ten minutes, then locked for ten (the login's limiter),
  answer 429 with `Retry-After`. This also slows guessing usernames with emails on the renewal form.

## Not done

- The limit is per address in memory: it resets when `xcp-api` restarts, and many addresses are not stopped (no captcha).
- Cancelling is the admin's; a customer has no cancel button. No refunds, proration or plan changes.
- Unit-tested (list, forbidden for others, date bounds, suspended account lifted, cancel then renew refused, 21st request limited, other address
  unaffected). The page was not opened in a browser.
