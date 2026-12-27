# Implementation roadmap

Order: fix what is broken first (phase 0), then the eight phases asked for. Within a phase, tasks are in the order they should be built.
Every task follows the project's rules: an ADR, a STATUS row, unit tests, an end-to-end check where it touches the system, and new
migrations only (never edit an applied one).

## Decisions needed from the owner first

| # | Decision | Why it matters |
|---|---|---|
| D1 | Move from "one login, one hosting account" to a client that owns many services (task 1.1) | Most CRM, cart and portal tasks depend on it. Without it, XCP stays a panel with a store, not a WHMCS alternative |
| D2 | Should XCP drive other panels (cPanel, DirectAdmin, Plesk) or only XCP servers? (task 3.3) | It is a different product: billing for other panels instead of a panel that bills |
| D3 | Must third parties add gateways and modules without rebuilding XCP? (task 8.2) | Decides between Go modules compiled in (simple) and plugin processes (much more work) |

## Phase 0: fix what is broken

Small changes, each its own commit. Details in BROKEN_FUNCTIONALITY.md.

| Task | Change | Test | Accepted when |
|---|---|---|---|
| 0.1 (B1) Keep tickets after termination | Migration rebuilding `tickets` with `ON DELETE SET NULL` | Unit: terminate, the ticket and its messages remain | A removed customer's tickets are still listed for admins |
| 0.2 (B2) Revenue without credit | `revenue` subtracts `credit_minor` | Unit: goodwill credit spent on an invoice leaves revenue unchanged | The dashboard matches money received |
| 0.3 (B3) Refunds in their own month | Report refunds by `refunded_at`, negative | Unit: a March sale refunded in May; March unchanged, May negative | Past months never change |
| 0.4 (B4) One open renewal invoice | Check and insert in one transaction; partial unique index | Unit: two concurrent raises, one invoice | No duplicate renewal invoices |
| 0.5 (B5) VAT number check | VIES lookup on profile save; store result and date; reverse charge only for valid numbers | Unit with a fake VIES: invalid number pays VAT | Invoices show the checked number |
| 0.6 (B7) PayPal webhook | CHECKOUT.ORDER.APPROVED, verified with PayPal's verify call, then capture with the existing key | Unit with a fake PayPal: approved without return, then captured once | No approved payment left uncaptured |
| 0.7 (B8) Billing mail through the queue | `notify` enqueues a mail job that retries | Unit: SMTP down, then up, mail arrives | No billing email lost |
| 0.8 (B11) Per-account errors do not stop the run | Log and continue, report failures in the job result | Unit: one account fails, others are suspended and reminded | One bad account blocks nobody |
| 0.9 (B6) Mark paid with a method and reference | Fields in the request | Unit | The admin's record shows how it was paid |
| 0.10 (B10) RHEL SSH unit | Link `ssh.service` to `sshd.service` in the RHEL installer | Alma e2e: change an SSH setting from the panel | SSH settings work on AlmaLinux |
| 0.11 (B9) Persistent lockout | Failure counters in the database | Unit: restart keeps the lock | Restart gives no new tries |

## Phase 1: core foundations

### 1.1 Clients that own services (needs D1)

- **Description:** a client record with profile, credit and contacts, owning any number of hosting accounts, domains and add-ons.
- **Backend:** new `internal/clients`. Billing reads the profile and credit from the client. `Place` attaches a new service to a
  signed-in client instead of always creating a login.
- **Frontend:** a client page for admins and resellers (services, invoices, credit, notes, tickets). The customer's area lists all
  their services, with a switcher.
- **Database:** `clients` table. A `client_id` column on `accounts`, `subscriptions`, `domain_registrations`, `orders`,
  `credit_ledger` and `billing_profiles`. The migration gives each account a client of its own. `subscriptions` gets its own id, with
  `account_id` kept unique.
- **API:** `/clients`, `/clients/{id}`, `/me/services`. The existing `/me/billing` keeps working for one-service clients.
- **Depends on:** nothing. Blocks 1.4, 1.5, 1.6 and 2.1.
- **Security:** every query scoped by client and seller. A login sees only its client's services. Team logins get per-service rights.
- **Tests:** a migration test on a copy of a real database; unit tests for scoping; e2e: one client buys two packages and a domain.
- **Accepted when:** an existing customer can buy a second hosting package without a second login, and old customers see no change.

### 1.2 Email verification

- **Backend:** a signed, single-use token emailed after ordering. Provisioning waits for verification, or verification gates the
  first billing email (owner's choice in settings).
- **Frontend:** a "check your email" step on the order status page; a resend button.
- **Database:** `email_verifications` (token hash, login, expiry).
- **API:** `POST /auth/verify-email`, `POST /auth/verify-email/resend`.
- **Security:** hashed tokens, 24-hour expiry, rate-limited resends.
- **Tests:** unit for token use, expiry and reuse; e2e order then verify.
- **Accepted when:** an unverified address gets only the verification email.

### 1.3 Self-service password reset

- **Backend:** request and complete endpoints. The token is random, hashed and valid for 30 minutes. Completing a reset ends all
  sessions and is audited.
- **Frontend:** "Forgot password" on the sign-in page; a set-password page.
- **Database:** `password_resets`.
- **API:** `POST /auth/password-reset`, `POST /auth/password-reset/complete`.
- **Security:** the same answer for known and unknown addresses; rate limit per address and per IP; second-factor users still need
  their second factor after the reset.
- **Tests:** unit for each rule above; e2e reset and sign in.
- **Accepted when:** a customer recovers access without staff, and no address enumeration is possible.

### 1.4 Contacts

- **Description:** people on a client who get chosen emails (billing, technical, all) and may get a login. Builds on the team logins.
- **Database:** `client_contacts`.
- **API:** `/me/contacts`, `/clients/{id}/contacts`.
- **Tests:** unit: billing email goes to billing contacts.
- **Accepted when:** invoices can go to an accountant who cannot change the site.

### 1.5 Product catalogue features

- **Description:** product groups shown as sections in the store; hidden products orderable by link; setup fees per cycle; trial
  periods; configurable options (choices that change price and limits); order rules (one per client, stock).
- **Database:** `product_groups`; `store_prices` gets `group_id`, `hidden`, `setup_minor`, `trial_days`. New `product_options` and
  `product_option_choices` tables.
- **Backend:** `chargeFor` adds setup fees on the first invoice. Options are applied to account limits the way add-ons already are.
- **Frontend:** store sections and option pickers; admin editors.
- **Depends on:** 1.1 for per-client rules.
- **Tests:** unit for prices with setup fee, option and coupon together; tax on the setup fee.
- **Accepted when:** a provider can sell "Business hosting, 3 sites option +$2, setup $10" from the store.

### 1.6 Cart and one checkout

- **Description:** several packages, domains (register or transfer) and add-ons, paid with one invoice.
- **Backend:** a cart held by the client or the browser; one invoice with many lines; provisioning one job per line.
- **Database:** `orders.lines` becomes the rule for every invoice (it exists for manual invoices), or an `invoice_items` table
  (cleaner, and needed for 2.1).
- **Depends on:** 1.1, 4.2 for transfers.
- **Tests:** e2e: hosting plus domain in one payment, both provisioned; one failure does not undo the other.
- **Accepted when:** WORKFLOW_AUDIT.md A5 and A13 work in one order.

### 1.7 Recorded terms acceptance

- Checkbox, with the terms version and the time stored on the order. Small; can ship with 1.6.

### 1.8 Manual approval and a fraud hook

- **Description:** a setting to hold paid orders for review, and an interface that scores an order before provisioning (no provider
  built in; MaxMind or FraudLabs as modules later).
- **Database:** a `held` order status.
- **Tests:** unit: a held order provisions only after approval.

### 1.9 Privacy export and anonymisation

- Export everything held about a client as JSON. Anonymise a removed client's personal fields on invoices after the legal retention
  period (a setting).

## Phase 2: financial system

### 2.1 Transactions

- **Description:** insert-only payment, refund and chargeback records; partial payments and partial refunds.
- **Backend:** `markPaid` writes a transaction. An invoice is paid when its transactions cover it. Refunds write negative
  transactions. Stripe and PayPal events link to them.
- **Database:** `transactions` (id, invoice, client, kind, gateway, gateway reference, amount, currency, fee, event id, created).
  Backfill one transaction per paid invoice from the existing columns.
- **API:** `/billing/transactions`; `POST /billing/orders/{id}/refund` takes an amount.
- **Depends on:** 1.1.
- **Security:** never updated or deleted; corrections are new rows; audited.
- **Tests:** a backfill test on a real database copy; unit: partial payment, partial refund, chargeback.
- **Accepted when:** every report total equals the sum of transactions.

### 2.2 Gateway interface (supports D3)

- **Description:** `gateway` package with an interface; Stripe, PayPal and bank transfer moved behind it unchanged.
- **Backend:** registry, per-gateway sealed settings, visibility per currency and per product.
- **Depends on:** 2.1.
- **Tests:** the existing billing tests must pass unchanged; a fake gateway in tests.
- **Accepted when:** a new gateway is a new package and a registry line, with no change in `internal/billing`.

### 2.3 Saved cards and automatic charging

- **Description:** Stripe customer and saved payment method; renewal invoices charged off-session on the due date; retries on days
  1, 3 and 5; a failed-payment email with a pay link.
- **Database:** `payment_methods` (gateway token only, never card data).
- **Security:** PCI scope stays with Stripe; Strong Customer Authentication handled by Stripe's off-session flow.
- **Tests:** unit with a fake Stripe: success, decline, retry, SCA required.
- **Accepted when:** WORKFLOW_AUDIT.md B5 and F2 to F4 work without the customer acting.

### 2.4 Invoice documents

- **Description:** PDF invoices rendered on the server and attached to the email; credit notes for refunds.
- **Tests:** a golden file of the PDF's text content.

### 2.5 Invoice editing, late fees

- Unpaid invoices editable, with the change audited. An optional late fee added once per overdue invoice.

### 2.6 Currencies

- The client's currency chosen at sign-up. Prices per currency, or converted with stored daily exchange rates (from a configurable
  source). Invoices stay in the currency they were issued in.

## Phase 3: infrastructure automation

### 3.1 Provisioner interface and node placement

- **Description:** a `provisioner` interface with the XCP implementation. Products name a server group; the store places new accounts on
  the least-loaded online node of the group.
- **Database:** `server_groups`, and a group on the product.
- **Depends on:** nothing (it can start in parallel with phase 1).
- **Tests:** e2e (nodes.sh): an order lands on a node; an offline node is skipped.
- **Accepted when:** store orders can fill several servers.

### 3.2 Capacity rules

- Limits per node (accounts, disk); placement respects them; an alert when a group is full.

### 3.3 Other panels (only if D2 says yes)

- cPanel/WHM, DirectAdmin and Plesk provisioners: create, suspend, unsuspend, terminate, change package, change password, usage sync.
- Each one needs a test server of that panel, which needs a licence.

## Phase 4: domain management

### 4.1 Registrar interface

- **Description:** extend `Registrar` with transfer, transfer status, nameservers, lock, privacy, EPP code, contacts and info (for sync).
- **Move it** to its own package with Namecheap behind it.

### 4.2 Transfers

- Transfer orders with an EPP code; status polling; renewal on transfer where the registry does it.

### 4.3 Daily sync

- Expiry date and status from the registrar each day; differences flagged for the admin.

### 4.4 Client domain pages

- Nameservers, lock, privacy, EPP code and contacts in the customer area.

### 4.5 A second registrar

- To prove the interface (for example ResellerClub or Enom).

**Tests for the phase:** a fake registrar for unit tests. One sandbox account (Namecheap has one) for a manual check, recorded in the
ADR. **Accepted when:** WORKFLOW_AUDIT.md D5 to D8 and D11 work against the sandbox.

## Phase 5: customer support

| Task | Change | Database |
|---|---|---|
| 5.1 Departments, priority, staff assignment | Ticket fields; staff areas per department | `ticket_departments`; columns on `tickets` |
| 5.2 Attachments | Stored outside the database, size and type limits, virus scan with the existing ClamAV | `ticket_attachments` |
| 5.3 Staff notifications and email-to-ticket | Email on new tickets; an inbound address piped to the panel (the mail system can already pipe to a script) | `ticket_messages.source` |
| 5.4 Predefined replies | Per department | `ticket_replies` |
| 5.5 Knowledgebase | Articles and categories, public and searchable | `kb_articles`, `kb_categories` |
| 5.6 Downloads | Files per product, shown to clients who own it | `downloads` |
| 5.7 Ticket reports | Response and resolution times | - |

Security for the phase: attachments are never executed or served inline, and their names are cleaned. Tests: unit for each, plus e2e
for email-to-ticket.

## Phase 6: automation

| Task | Change |
|---|---|
| 6.1 Split the daily run | One job per action and account (completes 0.8) |
| 6.2 Failure alerts | An alert when a job fails for good, through the existing alerts and webhooks |
| 6.3 Billing emails as templates | Into `notice_templates`, with variables and translations; a send log table |
| 6.4 Domain expiry sync | From 4.3, scheduled |
| 6.5 Configurable run times | The daily run's hour as a setting |

## Phase 7: business intelligence

| Task | Change |
|---|---|
| 7.1 Reports on transactions | From 2.1; old figures recomputed and compared once |
| 7.2 More views | Daily and weekly; by client, gateway and product; retention and churn |
| 7.3 Domain and ticket reports | Registrations, renewals, transfers; ticket times |
| 7.4 Export | CSV everywhere; PDF for the monthly summary |

Accepted when: every financial report reconciles with the sum of transactions, tested by a unit test that builds a month of activity.

## Phase 8: extensibility

| Task | Change |
|---|---|
| 8.1 Module guide | How to write a gateway, registrar or provisioner, with the fake ones as examples |
| 8.2 Server-side plugins (only if D3 says yes) | A plugin process speaking a small RPC, sandboxed, with its own sealed settings |
| 8.3 Webhook timestamps (S8) | Sign timestamp and body; document verification |
| 8.4 API rate limiting (S7) | Per token and per address |
| 8.5 Billing events | Webhooks for invoice created, paid, overdue, refunded; service suspended and terminated (some exist: `order.paid`) |

## Rough size

| Phase | Size | Notes |
|---|---|---|
| 0 | Small (11 commits) | Can start now |
| 1 | Large | 1.1 is the biggest single change in the plan |
| 2 | Large | 2.1 and 2.3 carry the most risk; test on copies of real data |
| 3 | Medium (3.1 to 3.2), large if 3.3 | 3.3 needs panel licences |
| 4 | Medium | Needs a registrar sandbox |
| 5 | Medium | |
| 6 | Small to medium | |
| 7 | Medium | After 2.1 |
| 8 | Small, large if 8.2 | |
