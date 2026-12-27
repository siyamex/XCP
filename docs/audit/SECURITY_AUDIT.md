# Security audit

Scope: authentication, access control, payments, webhooks, secrets and logs, as far as the code shows. No penetration test or dependency
scan was run for this audit.

## What is already strong

| Area | Evidence |
|---|---|
| Password storage | Argon2id (`internal/pwhash`) |
| Second factor | TOTP with replay protection (`logins.totp_last_step`), passkeys, recovery codes, an admin MFA policy |
| Sessions | Only SHA-256 hashes of session tokens are stored (`sessions.id_hash`); sessions can be listed and ended (`/me/sessions`) |
| CSRF | A token derived from the session (`auth.CSRFToken`), returned at sign-in |
| API tokens | Scoped, with an IP allow list (`internal/auth/tokens.go`) |
| Secrets at rest | Gateway keys, registrar keys, TOTP secrets and order passwords sealed with `internal/secretbox`. The password chosen at checkout is wiped once the account exists |
| Payments | Stripe webhooks signature-checked with a time tolerance; event ids de-duplicated in the same transaction that marks the invoice paid; PayPal amounts and currency checked against the invoice on capture; card data never touches the panel (hosted Checkout) |
| Provisioning | One unique job per paid order (`LockKey: order:<id>`), so a repeated event cannot make two accounts |
| Multi-store isolation | Every billing query is scoped by `seller_id` (`sellerOf`), so a reseller's store cannot see or change the admins' or another reseller's |
| Audit log | Append-only and hash-chained, with a verify endpoint (`/audit/verify`); financial actions are written in the same transaction as the change |
| Outgoing webhooks | HMAC-SHA256 signed; the dialer refuses private and local addresses (`internal/netguard`), so a webhook cannot reach internal services |
| Secrets in output | Gateway keys are never returned by the API; WP-CLI output is scrubbed of passwords (ADR-0180) |
| Privilege split | The web-facing API is unprivileged; root work goes through the agent over gRPC with an allow-list of programs (`execx`) |

## Findings

| # | Severity | Finding | Where | Fix |
|---|---|---|---|---|
| S1 | High (financial) | The EU reverse charge is granted to any tax ID, unchecked | `internal/billing/money.go:309` | VIES check, store the result, apply only to valid numbers |
| S2 | Medium | No self-service password reset. When it is added, it must use a single-use, short-lived, hashed token, the same answer for known and unknown addresses, a rate limit, and must end the user's sessions | `api/openapi.yaml` has none | Build as described |
| S3 | Medium | No email verification. Anyone can order with someone else's address; that person then gets the invoices, reminders and the account's notices | `billing.Place` | Confirm the address before provisioning, or before the first email that is not the confirmation |
| S4 | Medium | Invoice and receipt pages are public to anyone with the link. The order id has 80 random bits, so it cannot be guessed, but forwarded links show the buyer's name, address and tax ID with no expiry | `GET /store/orders/{id}/invoice` (security: []) | Show personal details only to a signed-in owner, or sign links with an expiry |
| S5 | Medium | Terminating an account deletes its tickets and notes, so evidence for disputes and abuse reports is lost | migration 0080 | See BROKEN_FUNCTIONALITY.md B1 |
| S6 | Low | Login lockout counters are in memory and reset on restart | `internal/auth/limiter.go` | Persist them, or document it |
| S7 | Low | General API calls are not rate-limited; only sign-in and the public store forms are | `internal/auth/limiter.go`, `billing.limit` | A per-token and per-address limit in the HTTP layer |
| S8 | Low | Outgoing webhook signatures cover the body only, with no timestamp, so a receiver cannot reject an old request replayed later except by tracking `X-XCP-Delivery` ids | `internal/webhooks/webhooks.go:456-466` | Sign `timestamp.body` and send the timestamp, as Stripe does |
| S9 | Low | The audit chain cannot show that the newest entries were deleted (documented in `internal/audit/audit.go:121`) | `internal/audit` | Ship the chain head off the server (syslog, the backup destination) |
| S10 | Low | Invoice rows are changed in place (status, detail, refunded_at), so the order table itself is not an immutable record; the audit log is | `orders` | Payments and refunds as their own insert-only rows |
| S11 | Info | Fraud screening is absent; the store relies on Stripe's and PayPal's own checks | - | A fraud module hook before provisioning |

## Questions the prompt asked, answered

| Question | Answer |
|---|---|
| Concurrent payment processing | Safe: the paid transition checks the status inside the transaction, and SQLite serialises writers |
| Duplicate invoice generation | Possible in a narrow race (BROKEN_FUNCTIONALITY.md B4) |
| Duplicate provisioning | Prevented (unique job per order) |
| Webhook replay (incoming) | Prevented for Stripe (event ids and signature time tolerance). PayPal has no incoming webhook |
| Permission bypass and cross-customer access | Not found in the billing code read; resources are scoped by principal and seller. An exhaustive check of all 460 endpoints was not done here. Access rules are tested per feature in the unit tests and e2e suites (for example resellers.py, staff.py, team.py), not by one suite across the whole API |
| Sensitive data in logs and responses | Gateway secrets are sealed and never returned. A failed billing email logs its subject only. The buyer's details are in public invoice links (S4) |
| Backup and restore | System backups and account backups exist with tests (sysbackup.py, backups.py). Restoring the panel's own database was not tried in this audit |
