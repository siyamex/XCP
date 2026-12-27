# Workflow audit

Each step is marked **works**, **partial**, **missing** or **unverified**, with where it happens. "Tested" names the automated test that
covers the step. None of these were re-run against a live gateway or registrar for this audit.

## A. New hosting customer

| # | Step | Result | Where |
|---|---|---|---|
| 1 | Customer registers | partial | No sign-up page; the store order form creates the login (`billing.Place`) |
| 2 | Verifies email | **missing** | Any address is accepted |
| 3 | Selects a package | works | `GET /store/plans`, StorePage |
| 4 | Configures it | partial | Billing cycle, domain and username only; no configurable options |
| 5 | Selects or registers a domain | partial | The hosting order takes a domain name but does not register it; registration is a second order (`POST /store/domain-orders`) |
| 6 | Completes checkout | works | `POST /store/orders`, coupon and tax applied (TestCouponsAndQuote) |
| 7 | Invoice generated | works | The order is the invoice (`orders`) |
| 8 | Pays | works | Stripe Checkout, PayPal, bank transfer or credit |
| 9 | Gateway confirms | works | Stripe signed webhook, de-duplicated by event id; PayPal by server-side capture |
| 10 | Transaction recorded | partial | Columns on the invoice; no transaction row |
| 11 | Invoice marked paid | works | `markPaid`, number given in the same transaction (TestReceiptsAreNumbered) |
| 12 | Hosting account created | works | `JobProvision` → `accounts.Create` → agent (billing.py, TestPaidOrderBecomesOneAccount) |
| 13 | Domain registered or linked | partial | Only through the separate domain order; Namecheap module tested against a fake |
| 14 | Welcome email | works | TestCustomerEmails |
| 15 | Active service in the portal | works | The customer signs in with the chosen password (billing.py) |

**Gaps:** no email verification; hosting and domain cannot be bought together; the account always lands on the main server, never a node.
**Failure handling:** a taken username or a wrong amount sets the order to `needs_attention` for a person; the admin fixes it and retries
(TestTakenNameNeedsAttentionThenRetry, TestWrongAmountNeedsAPerson).

## B. Recurring billing

| # | Step | Result | Where |
|---|---|---|---|
| 1 | Active service | works | `subscriptions` row per account |
| 2 | Upcoming billing date found | works | Daily job, `paid_until` minus the "days before" setting |
| 3 | Renewal invoice generated | works, with a race | `raiseRenewal`; see BROKEN_FUNCTIONALITY.md B4 |
| 4 | Customer notified | works, fragile | Email sent once; a failed send is dropped (B8) |
| 5 | Customer pays | works | By hand each period; nothing is charged automatically |
| 6 | Payment verified | works | As in A9 |
| 7 | Invoice marked paid | works | |
| 8 | Next date calculated | works | `renewed`: from the later of now and `paid_until`, so paying early keeps the days left |
| 9 | Service stays active | works | TestInvoicesBeforeTheEndRemindersAndCredit |

**Gap:** no automatic charging, so every renewal depends on the customer acting. Month-end date arithmetic (`addCycle`) was not reviewed.

## C. Overdue payment and suspension

| # | Step | Result | Where |
|---|---|---|---|
| 1 | Invoice becomes overdue | works | `due_at` |
| 2 | Reminder | works | 1, 3 and 7 days late (`remindInvoices`) |
| 3 | Grace period ends | works | Grace days setting |
| 4 | Suspension attempted | works | `accounts.Suspend` through the agent |
| 5 | Server confirms | works, with a flaw | The state changes only after the agent call succeeds. A temporary error on one account stops the rest of that day's run for the store (BROKEN_FUNCTIONALITY.md B11) |
| 6 | Status updated | works | `subscriptions.state = 'suspended'` |
| 7 | Customer notified | works | "Your hosting was suspended" email |
| 8 | Customer pays | works | From the store with username and email, or the client area |
| 9 | Payment confirmed | works | |
| 10 | Unsuspended automatically | works | `renewed`; an admin's own suspension is never lifted by a payment (TestRenewalsSuspendAndRenewLifts) |
| 11 | Restoration notice | works | "Renewal received" email |

**Gaps:** one failing account blocks the others (B11). The emails share B8's risk. Termination after more days is available but off by default.

## D. Domain registration and renewal

| # | Step | Result | Where |
|---|---|---|---|
| 1 | Customer searches | works | RDAP lookup; refuses lookups of local servers (TestRDAPRefusesLocalServers) |
| 2 | Availability checked | works | |
| 3 | Selects the domain | works | One TLD price per year |
| 4 | Pays | works | |
| 5 | Registrar receives the request | unverified | Namecheap module; only tested against a fake. Without a registrar, an admin registers by hand and marks it registered |
| 6 | Registrar response recorded | partial | Success or failure in the job log and order detail |
| 7 | Status synchronised | **missing** | Never checked against the registrar |
| 8 | Customer manages nameservers | **missing** | |
| 9 | Renewal invoice | works | `domainRenewals` |
| 10 | Expiry reminders | works | Invoice reminders |
| 11 | Renewal processed | unverified | `Registrar.Renew`, fake only |

**Gaps:** transfers, nameservers, contacts, lock, privacy, EPP codes, registrar sync. A domain registered elsewhere and transferred
cannot be handled at all.

## E. Customer cancellation

| # | Step | Result | Where |
|---|---|---|---|
| 1 | Customer asks to cancel | works | `POST /me/billing/cancel` |
| 2 | Chooses when | partial | End of the paid period only; immediate cancellation is an admin action |
| 3 | Request recorded | works | `subscriptions.cancelled`, `subscription_cancellations` (for reports) |
| 4 | Staff review | **missing** | Takes effect without review; the customer can undo it (`/me/billing/resume`) |
| 5 | Cancelled at the right time | works | Suspended when the paid time ends (TestCancelAtTheEndOfThePaidTime) |
| 6 | Hosting terminated | works, opt-in | `terminateLapsed` after the set days |
| 7 | Domains handled separately | works | Domain registrations have their own renewals |
| 8 | Confirmation email | works | "Your hosting has ended" |
| 9 | Billing history stays | works for invoices, **broken for tickets** | `orders` survive; tickets are deleted with the account (B1) |

Open upgrade and add-on invoices are withdrawn on cancellation (TestCancelWithdrawsAnOpenUpgrade).

## F. Failed payment recovery

| # | Step | Result | Where |
|---|---|---|---|
| 1 | Payment fails | works | Stripe Checkout fails or is abandoned; the invoice stays open |
| 2 | Failure recorded | partial | Only when Stripe cannot be reached (needs_attention or a bank-transfer fallback); a declined card leaves no trace |
| 3 | Customer notified | **missing** | No failed-payment email |
| 4 | Retry scheduled | **missing** | No saved payment method to retry |
| 5 | Another method | works | The invoice page offers every enabled method (TestStripeDownFallsBackToBankTransfer) |
| 6 | Payment updates the invoice | works | |
| 7 | Duplicates prevented | works | Event-id de-duplication, status check in the paying transaction, one provisioning job per order |
| 8 | Service status right | works | Suspension and unsuspension follow `paid_until` |

**Gap:** the customer is never told a payment failed; the normal reminders are the only signal. A PayPal approval without a return is
lost (B7).
