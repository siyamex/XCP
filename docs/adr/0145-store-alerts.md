# ADR-0145: The store raises admin alerts

- Status: accepted
- Date: 2026-12-16
- Feature: ADM-NOT-02 (alerts), ADM-DEV-05, after ADR-0144

Things the store needs a person for were only visible on the store page. They now also open alerts of a new kind `store` (the admin's alert contacts, by email or
webhook, and the Alerts page, as for the other kinds; the kind can be switched off with the others):

- **Orders need attention** (warning): a paid order that could not become an account, or a payment that did not match its order.
- **Disputed payments** (critical): a customer disputed a payment (ADR-0144).
- **Domains to register** (warning): paid domain orders waiting for the admin (ADR-0141).

They are found by the alerts check (every five minutes) like every other kind, open after two checks in a row, and **resolve by themselves** when the count is back
to zero. Each alert says what to do. Counting is read-only. Not done: no alert for subscriptions about to end or suspended for non-payment (the customer is
written to; the summary strip shows the counts), no per-order alert text (one alert per kind, with a count). Unit-tested; the e-mail delivery of alerts is
unchanged.
