# ADR-0127: The storefront, stage 1

- Status: accepted
- Date: 2026-12-16
- Feature: ADM-DEV-05 (billing), new: a built-in public store

## Context

Until now XCP only connected to outside billing systems (WHMCS and FOSSBilling modules). The request is a built-in way to sell hosting: a public
page with the packages, a checkout with payment, and the account made by itself. A full billing system (invoices, renewals, domains, tax) is a
product of its own, so it is built in stages. **This stage sells hosting packages once, paid by Stripe, and makes the account.**

## Decision

- **Packages for sale**: the admin sets price, currency (three-letter code), a short text and a "for sale" switch per admin-owned package
  (`store_prices`, `PUT /billing/prices/{id}`). Money is whole minor units (`500` = 5.00). Reseller packages cannot be sold here.
- **Public routes** (no login, same-origin rule of the other public POSTs): `GET /store/plans`, `POST /store/orders`, `GET /store/orders/{id}`
  (status only), `POST /store/stripe-webhook`. The SPA serves the page at `/store`.
- **An order** holds package, email, username, domain and the chosen password, which is **sealed** (`secretbox`, bound to the order id) and
  erased once the account exists. Username and domain are checked against existing accounts before any charge.
- **Stripe Checkout** (hosted page) is created with plain HTTPS calls: no SDK. The `Idempotency-Key` is the order id. The secret key and the
  webhook signing secret are saved sealed through `PUT /billing/settings` and never returned. `XCP_STRIPE_API` points the client at a fake
  server in tests.
- **Only the webhook marks an order paid.** Coming back from Stripe's page proves nothing; the store page waits for the order to become active.
  The signature is HMAC-SHA256 over the raw body with a five-minute tolerance. A paid `checkout.session.completed` (or
  `async_payment_succeeded`) counts only if the session id, amount and currency equal what the order asked for; otherwise the order is
  `needs_attention`. Event ids are remembered (`stripe_events`), and the move to `paid` is a guarded `UPDATE` in the same transaction as the
  job: a replayed event, a second event for the same order and a double click make one job.
- **Paid order to account**: job `billing.provision` (LockKey `order:<id>`, unique) calls `accounts.Create` as the system admin. A taken name or a
  refused input makes the order `needs_attention` with the reason (no endless retry); the admin fixes the cause and presses Try again. Other
  errors are retried by the queue.
- **Admin**: the page "Store and billing" has Stripe settings, prices, and the order list with "Mark as paid" (bank transfer, or an event that
  never came) and "Try again". Every change is audited.
- **Open orders are capped** at 200 unpaid in the last hour, so the public form cannot fill the database. There is no per-IP limit yet.

## Not done (said plainly)

- **No renewals or recurring billing**: a paid order is a one-off payment; accounts are never suspended for non-payment.
- **No invoices, tax or VAT, refunds, disputes, receipts or emails to the customer.** Stripe sends its own receipt.
- **No domain search or registration.** It needs a registrar; none is chosen yet.
- One account per order; no client area for orders or a client record apart from the account's own login.
- **Stripe was only run against a fake**, never live or in test mode with real keys.
- No per-IP rate limit and no captcha on the public order form.

## Consequences

- The customer signs in to the normal panel with the username and password chosen at checkout.
- The domain's DNS must point at this server; the account's zone is created as usual.
- Tested: unit tests (`internal/billing`: order, signature, replay, wrong amount, taken name and retry, free plan, refusals) and
  `test/e2e/install/billing.py` against the real API with a fake Stripe.
