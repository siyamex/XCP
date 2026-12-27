# Master feature audit

Generated from the same list as FEATURE_COMPLETENESS.json. Status words are defined in [README.md](README.md).

## Totals

| Module | Features | Implemented | Partial | Not implemented | Broken | Needs verification |
|---|---|---|---|---|---|---|
| M1 Customer and CRM | 25 | 8 | 10 | 7 | 0 | 0 |
| M2 Products and Services | 21 | 10 | 4 | 7 | 0 | 0 |
| M3 Orders and Checkout | 20 | 11 | 3 | 6 | 0 | 0 |
| M4 Billing and Invoicing | 31 | 14 | 9 | 6 | 0 | 2 |
| M5 Payment Gateways | 14 | 9 | 2 | 3 | 0 | 0 |
| M6 Hosting and Servers | 20 | 13 | 1 | 6 | 0 | 0 |
| M7 Domains | 16 | 7 | 3 | 6 | 0 | 0 |
| M8 Support Tickets | 15 | 3 | 4 | 6 | 1 | 1 |
| M9 Customer Portal | 14 | 7 | 3 | 3 | 0 | 1 |
| M10 Admin and Staff | 9 | 7 | 2 | 0 | 0 | 0 |
| M11 Automation | 10 | 4 | 1 | 4 | 1 | 0 |
| M12 Email and Notifications | 9 | 3 | 2 | 4 | 0 | 0 |
| M13 Security | 13 | 10 | 2 | 1 | 0 | 0 |
| M14 Reports | 14 | 6 | 3 | 5 | 0 | 0 |
| M15 Developer Framework | 9 | 4 | 3 | 2 | 0 | 0 |
| **All** | **240** | **116** | **52** | **66** | **2** | **4** |

## M1 Customer and CRM

| Feature | Priority | Status | Evidence | Tables | Endpoints | Missing or problem |
|---|---|---|---|---|---|---|
| Customer registration | P0 | PARTIALLY IMPLEMENTED | internal/billing/service.go (Place); web/src/pages/StorePage.tsx | orders, logins, accounts | POST /store/orders | Only by buying a hosting package: the order creates the hosting account and its login. No sign-up without a purchase. |
| Customer login and logout | P0 | IMPLEMENTED | internal/auth/service.go; internal/httpapi/handlers.go; test/e2e/install/signin.py | logins, sessions | POST /auth/login, POST /auth/logout | - |
| Email verification | P0 | NOT IMPLEMENTED | no code found (only OIDC email_verified handling) | - | - | Store orders accept any email address; nothing confirms it. |
| Password reset (self-service) | P0 | NOT IMPLEMENTED | no forgot/reset endpoint in api/openapi.yaml | - | - | A customer who forgets the password needs an admin or reseller (PUT /accounts/{id}/password). No reset email or token. |
| Customer profile | P0 | PARTIALLY IMPLEMENTED | internal/billing/money.go (Profile); web/src/pages/BillingPage.tsx | billing_profiles, logins | GET/PUT /me/billing/profile, PUT /billing/accounts/{id}/profile | One JSON profile per hosting account: name, company, address, country, tax ID, phone. |
| Individual and company accounts | P1 | PARTIALLY IMPLEMENTED | internal/billing/money.go | billing_profiles | /me/billing/profile | A company name field only; no account type. |
| Multiple contacts per customer | P1 | PARTIALLY IMPLEMENTED | internal/team (subuser logins with permissions) | logins (subuser) | /team/{id} | Team logins give panel access; there are no billing contacts and no per-contact email routing. |
| Billing address | P0 | IMPLEMENTED | internal/billing/money.go; orders.buyer snapshot | billing_profiles, orders | /me/billing/profile | Snapshot kept on each invoice (orders.buyer). |
| Multiple addresses | P2 | NOT IMPLEMENTED | - | - | - | One address per account. |
| Customer account status | P0 | IMPLEMENTED | internal/accounts; internal/auth | accounts.status, logins.status | /accounts/{id}/suspend, /accounts/{id}/unsuspend | - |
| Customer groups | P2 | NOT IMPLEMENTED | - | - | - | No groups, no group pricing or discounts. |
| Internal customer notes | P1 | IMPLEMENTED | internal/accounts (Note); migration 0026 | account_notes | /accounts/{id}/note | - |
| Customer activity history | P1 | PARTIALLY IMPLEMENTED | internal/audit | audit_log | GET /audit | Admins filter the audit log; there is no per-customer timeline page. |
| Customer service history | P1 | PARTIALLY IMPLEMENTED | internal/billing (Orders, Subscriptions) | orders, subscriptions, account_addons | /billing/orders | One hosting service per account by design (subscriptions.account_id is the key). |
| Customer invoice history | P0 | IMPLEMENTED | internal/billing/renewals.go (Billing); web/src/pages/BillingPage.tsx | orders | GET /me/billing, GET /billing/invoices | - |
| Customer payment history | P0 | PARTIALLY IMPLEMENTED | orders.method, paid_at, payment_intent | orders | GET /me/billing | Payments are fields on the invoice row; no transactions table, one payment per invoice. |
| Customer credit balance | P0 | IMPLEMENTED | internal/billing/invoices.go (applyCredit, AddCredit) | credit_ledger | POST /billing/accounts/{id}/credit, POST /me/billing/invoices/{id}/credit | Ledger per currency. |
| Custom customer fields | P2 | NOT IMPLEMENTED | - | - | - | - |
| Tax identification | P0 | PARTIALLY IMPLEMENTED | internal/billing/money.go:309 | billing_profiles | /me/billing/profile | Stored and printed, never validated (no VIES); any value triggers the EU reverse charge. |
| Customer search and filtering | P0 | IMPLEMENTED | internal/search; internal/accounts | accounts | GET /search, GET /accounts | - |
| Customer account suspension | P0 | IMPLEMENTED | internal/accounts (Suspend); agent | accounts | /accounts/{id}/suspend | Real suspension on the server through the agent. |
| Customer data export (privacy) | P1 | NOT IMPLEMENTED | - | - | - | Backups export hosting data; no export of the personal and billing data held about a customer. |
| Customer data deletion and privacy workflow | P1 | PARTIALLY IMPLEMENTED | internal/accounts (Terminate); migration 0080 | accounts, tickets, orders | POST /accounts/{id}/terminate | Termination deletes the account and cascades its tickets; invoices keep the buyer snapshot. No anonymisation or retention policy. |
| Duplicate customer detection | P2 | NOT IMPLEMENTED | - | - | - | Only username and domain uniqueness. |
| Self-service account management | P0 | PARTIALLY IMPLEMENTED | web/src/pages/BillingPage.tsx, MyPlanPage.tsx | - | /me/* | Profile, password, 2FA, plan, invoices yes; email change, password reset, contacts no. |

## M2 Products and Services

| Feature | Priority | Status | Evidence | Tables | Endpoints | Missing or problem |
|---|---|---|---|---|---|---|
| Product categories and groups | P1 | NOT IMPLEMENTED | - | - | - | The store is a flat list of packages. |
| Product creation and editing | P0 | IMPLEMENTED | internal/plans; internal/billing/service.go (SetPrice) | packages, store_prices, store_cycles | /packages, /billing/prices | Products are hosting packages; domains and add-ons are separate kinds. |
| Product descriptions | P1 | IMPLEMENTED | store_prices.blurb | store_prices | /billing/prices/{id} | - |
| Billing cycles (one-time, monthly, quarterly, semiannual, annual, 2 and 3 years) | P0 | IMPLEMENTED | migration 0102; internal/billing/service.go | store_cycles, subscriptions.cycle | /billing/prices/{id} | Covered by TestCyclesAndProfileOnOrder. |
| Free products | P1 | IMPLEMENTED | TestFreePlanAndRefusals | orders.method='free' | POST /store/orders | - |
| Trial products | P2 | NOT IMPLEMENTED | - | - | - | - |
| Setup fees | P1 | NOT IMPLEMENTED | internal/billing/extras.go (manual invoice only) | - | - | Only by a manual invoice raised by hand. |
| Product add-ons | P1 | IMPLEMENTED | internal/billing/extras.go; TestAddonsRaiseRenewLapseAndStop | store_addons, account_addons | /billing/addons, /me/billing/addons | Applied to the account's limits. |
| Configurable product options | P1 | NOT IMPLEMENTED | - | - | - | Add-ons are the nearest thing. |
| Custom pricing per customer | P2 | PARTIALLY IMPLEMENTED | coupons, manual invoices | coupons | /billing/coupons | No per-customer price override. |
| Product visibility and hidden products | P1 | PARTIALLY IMPLEMENTED | store_prices.for_sale | store_prices | /billing/prices/{id} | On sale or not; no hidden-but-orderable-by-link. |
| Ordering restrictions | P2 | NOT IMPLEMENTED | - | - | - | No stock, one-per-customer or required-domain rules. |
| Product bundles | P2 | NOT IMPLEMENTED | - | - | - | - |
| Promotional pricing (coupons) | P1 | IMPLEMENTED | internal/billing/coupons.go; TestCouponsAndQuote | coupons | /billing/coupons | Percent or fixed, once or recurring, expiry, use limit, packages and cycles. |
| Upgrades | P0 | IMPLEMENTED | TestUpgradeNowIsProrated | orders (kind=upgrade) | POST /me/billing/upgrade | Prorated now; the account moves when paid. |
| Downgrades | P1 | PARTIALLY IMPLEMENTED | TestPlanChangeAtRenewal | subscriptions.next_package_id | PUT /me/billing/plan | At the next renewal only; no credit for the rest of the period. |
| Service cancellation | P0 | IMPLEMENTED | TestCancelAtTheEndOfThePaidTime | subscriptions.cancelled, subscription_cancellations | POST /me/billing/cancel, POST /me/billing/resume | End of the paid period; immediate cancellation is an admin action. |
| Service renewal | P0 | IMPLEMENTED | internal/billing/renewals.go | subscriptions, orders | POST /me/billing/renew, POST /store/renew | - |
| Service status management | P0 | IMPLEMENTED | subscriptions.state; accounts.status | subscriptions, accounts | /billing/subscriptions/{id} | - |
| Custom product fields | P2 | NOT IMPLEMENTED | - | - | - | - |
| Non-hosting product types | P1 | PARTIALLY IMPLEMENTED | domains, add-ons, manual invoice lines | domain_prices, store_addons | - | No generic product (licence, VPS, SSL certificate, service with a manual or module fulfilment). |

## M3 Orders and Checkout

| Feature | Priority | Status | Evidence | Tables | Endpoints | Missing or problem |
|---|---|---|---|---|---|---|
| Product catalogue | P0 | IMPLEMENTED | web/src/pages/StorePage.tsx | store_prices | GET /store/plans | - |
| Shopping cart with several products | P1 | NOT IMPLEMENTED | - | - | - | One package per order; a domain is a separate order. |
| Domain search during checkout | P1 | PARTIALLY IMPLEMENTED | internal/billing/domains.go (SearchDomain, RDAP) | domain_prices | GET /store/domains/search | Search exists for the domain order, not inside the hosting order. |
| Domain registration with hosting (one order) | P1 | NOT IMPLEMENTED | - | - | - | Two orders and two payments. |
| Domain transfer with hosting | P1 | NOT IMPLEMENTED | - | - | - | - |
| Discount codes | P1 | IMPLEMENTED | internal/billing/coupons.go | coupons | POST /store/quote | - |
| Registration during checkout | P0 | IMPLEMENTED | internal/billing/service.go (Place, provisionJob) | orders.password_sealed | POST /store/orders | The chosen password is sealed (secretbox) and wiped after provisioning. |
| Existing customer checkout | P0 | PARTIALLY IMPLEMENTED | client area: upgrade, add-ons, renew, domains | - | /me/billing/* | A second hosting service creates a second account and a second login. |
| Payment method selection | P0 | IMPLEMENTED | internal/billing/invoices.go (Pay) | orders.method | POST /store/orders/{id}/pay | Stripe, PayPal, bank transfer, credit. |
| Terms and conditions acceptance | P1 | PARTIALLY IMPLEMENTED | web/src/pages/StorePage.tsx:171 | - | - | A link is shown; acceptance is not a checkbox and is not recorded. |
| Order confirmation | P0 | IMPLEMENTED | TestCustomerEmails; StorePage Status | orders | GET /store/orders/{id} | - |
| Pending orders | P0 | IMPLEMENTED | statuses awaiting_payment, needs_attention | orders | GET /billing/orders | - |
| Manual order approval | P1 | NOT IMPLEMENTED | - | - | - | Paid orders always provision; only failures wait for a person. |
| Automatic order acceptance | P0 | IMPLEMENTED | internal/billing/service.go (markPaid -> JobProvision) | jobs | - | - |
| Fraud verification | P1 | NOT IMPLEMENTED | - | - | - | Only rate limits on the public form. |
| Order cancellation | P1 | IMPLEMENTED | internal/billing (CancelInvoice) | orders | POST /billing/orders/{id}/cancel | Unpaid orders. |
| Order modification | P2 | NOT IMPLEMENTED | - | - | - | - |
| Order status tracking | P0 | IMPLEMENTED | StorePage Status | orders | GET /store/orders/{id} | - |
| Order history | P0 | IMPLEMENTED | BillingAdmin.tsx | orders | GET /billing/orders | - |
| Checkout-to-provisioning workflow | P0 | IMPLEMENTED | test/e2e/install/billing.py; TestPaidOrderBecomesOneAccount | orders, jobs, accounts | - | e2e uses a fake Stripe; no live gateway tried here. |

## M4 Billing and Invoicing

| Feature | Priority | Status | Evidence | Tables | Endpoints | Missing or problem |
|---|---|---|---|---|---|---|
| Automatic invoice generation | P0 | IMPLEMENTED | internal/billing/renewals.go (raiseRenewal); TestInvoicesBeforeTheEndRemindersAndCredit | orders, subscriptions | - | Days before the end are a setting. |
| Manual invoices | P0 | IMPLEMENTED | internal/billing/extras.go; TestManualInvoice | orders (kind=manual, lines) | POST /billing/invoices | - |
| Recurring and one-time invoices | P0 | IMPLEMENTED | renewals.go | orders, subscriptions | - | - |
| Invoice numbering | P0 | IMPLEMENTED | service.go:761 (MAX+1 per seller in the paying transaction); TestReceiptsAreNumbered | orders.invoice_no (unique per seller) | - | Numbers are given at payment, so unpaid invoices have none (proforma model). |
| Invoice PDF | P1 | PARTIALLY IMPLEMENTED | web/src/pages/InvoiceView.tsx | - | GET /store/orders/{id}/invoice | A printable page saved as PDF by the browser; no PDF file is generated or attached to emails. |
| Invoice customisation | P2 | PARTIALLY IMPLEMENTED | seller details in settings; branding | - | /billing/settings | No template editor. |
| Invoice editing | P1 | NOT IMPLEMENTED | - | - | - | An unpaid invoice can be cancelled and raised again, not edited. |
| Invoice cancellation | P0 | IMPLEMENTED | CancelInvoice | orders | POST /billing/orders/{id}/cancel | - |
| Due dates, paid, unpaid and overdue | P0 | IMPLEMENTED | orders.due_at, remindInvoices | orders | - | - |
| Partial payments | P1 | NOT IMPLEMENTED | - | - | - | Credit can cover part; the rest is one payment. |
| Multiple line items | P1 | PARTIALLY IMPLEMENTED | orders.lines (JSON) | orders | - | Manual, upgrade and add-on invoices only; renewals are one line. |
| Discounts | P1 | IMPLEMENTED | orders.discount_minor | orders, coupons | - | - |
| Taxes | P0 | IMPLEMENTED | internal/billing/money.go (chargeFor) | orders.tax_* | /billing/settings | One rate per country; prices with or without tax. |
| VAT | P0 | PARTIALLY IMPLEMENTED | money.go:309 | orders.reverse_charge | - | Reverse charge without VAT number validation; no regional or compound taxes. |
| Multiple currencies | P1 | PARTIALLY IMPLEMENTED | each price has a currency; credit per currency | store_prices.currency | - | The customer cannot choose a currency. |
| Exchange rate management | P2 | NOT IMPLEMENTED | - | - | - | - |
| Credit balance and application | P0 | IMPLEMENTED | invoices.go (applyCredit) | credit_ledger | - | New invoices use credit first. |
| Refund management | P0 | PARTIALLY IMPLEMENTED | renewals.go (Refund); TestRefund | orders.refunded_at, credit_ledger | POST /billing/orders/{id}/refund | Full refunds only (card, PayPal or credit). A partial refund made at Stripe is only noted. |
| Transaction management | P0 | PARTIALLY IMPLEMENTED | orders.method, payment_intent, paypal_order | orders, stripe_events | - | No transactions table: one payment per invoice, no history of attempts. |
| Payment reconciliation | P1 | NOT IMPLEMENTED | - | - | - | Nothing compares the gateways' records with the invoices. |
| Late payment fees | P2 | NOT IMPLEMENTED | - | - | - | - |
| Invoice reminders and overdue notices | P0 | IMPLEMENTED | invoices.go (remindInvoices) | orders.reminded | - | Issued, due, and 1, 3 and 7 days late. |
| Proration and mid-cycle upgrades | P1 | IMPLEMENTED | TestProrate, TestUpgradeNowIsProrated | orders (kind=upgrade) | POST /me/billing/upgrade | - |
| Billing cycle change | P2 | NEEDS VERIFICATION | renewed() takes the cycle of what was paid | subscriptions.cycle | - | Not traced end to end from the client area. |
| Payment receipts | P0 | IMPLEMENTED | Receipt; TestReceiptKeepsTheSellerAndTaxOfThatDay | orders | GET /store/orders/{id}/receipt | - |
| Credit adjustments | P0 | IMPLEMENTED | AddCredit | credit_ledger | POST /billing/accounts/{id}/credit | With a reason and the actor. |
| No duplicate invoices for one period | P0 | PARTIALLY IMPLEMENTED | renewals.go:118 (check) and :164 (insert) | orders | - | The open-invoice check runs outside the insert transaction and no unique index backs it; invoices do not record the period they cover. |
| No duplicate payment processing | P0 | IMPLEMENTED | service.go:734-775 (event id, status check and job in one transaction) | stripe_events, jobs | /store/stripe-webhook | Unique provisioning job per order. |
| Immutable financial audit trail | P0 | PARTIALLY IMPLEMENTED | internal/audit (hash chain); orders rows | audit_log, orders | GET /audit/verify | Events are chained, but invoice rows themselves are updated in place. |
| Payment failures and retries | P1 | NOT IMPLEMENTED | - | - | - | No saved payment methods, so nothing to retry; a failed checkout leaves the invoice open. |
| Timezone and billing-date boundaries | P1 | NEEDS VERIFICATION | store.FormatTime (UTC) | - | - | Dates are UTC; month-end cycle arithmetic (addCycle) not reviewed in this audit. |

## M5 Payment Gateways

| Feature | Priority | Status | Evidence | Tables | Endpoints | Missing or problem |
|---|---|---|---|---|---|---|
| Multiple gateways | P0 | IMPLEMENTED | stripe.go, paypal.go, invoices.go | - | /billing/settings | Stripe, PayPal, bank transfer, credit. |
| Gateway configuration and enable/disable | P0 | IMPLEMENTED | service.go (SaveSettings); TestPaymentsOffWithoutKeys | settings (sealed) | PUT /billing/settings | Keys sealed with secretbox. |
| Card payments | P0 | IMPLEMENTED | stripe.go (hosted Checkout) | orders.stripe_session | POST /store/orders/{id}/pay | No card data touches the panel. |
| PayPal | P1 | IMPLEMENTED | paypal.go (Orders v2, capture on return); TestPayPal | orders.paypal_order | POST /store/orders/{id}/paypal-capture | No PayPal webhook: if the buyer never returns, the approved payment is not captured. |
| Bank transfer and offline payments | P0 | IMPLEMENTED | TestBankTransferOnlyStore | orders | POST /billing/orders/{id}/paid | - |
| Local payment gateways | P2 | NOT IMPLEMENTED | - | - | - | - |
| Recurring or tokenised payments | P1 | NOT IMPLEMENTED | stripe.go:36 mode=payment | - | - | Every invoice is paid by hand. |
| Webhook verification | P0 | IMPLEMENTED | stripe.go (verifySignature with time tolerance) | stripe_events | /store/stripe-webhook | PayPal is verified by the server-side capture call. |
| Transaction IDs | P0 | IMPLEMENTED | orders.payment_intent ("paypal:" prefix for PayPal) | orders | - | - |
| Failed payment handling | P1 | PARTIALLY IMPLEMENTED | TestStripeDownFallsBackToBankTransfer; TestWrongAmountNeedsAPerson | orders | - | No failed-payment notice to the customer. |
| Refund processing | P0 | IMPLEMENTED | Refund, refundPayPal; TestRefund | orders | POST /billing/orders/{id}/refund | Full refunds only. |
| Manual payment recording | P0 | IMPLEMENTED | MarkPaid | orders | POST /billing/orders/{id}/paid | Always recorded as method "bank"; no reference or amount field. |
| Gateway logs | P1 | PARTIALLY IMPLEMENTED | stripe_events (ids only), audit | stripe_events, audit_log | - | No request/response log per gateway. |
| Pluggable gateway architecture | P0 | NOT IMPLEMENTED | gateways are coded into internal/billing | - | - | Adding a gateway means changing the billing package. |

## M6 Hosting and Servers

| Feature | Priority | Status | Evidence | Tables | Endpoints | Missing or problem |
|---|---|---|---|---|---|---|
| Register and manage several servers | P0 | IMPLEMENTED | internal/nodes; test/e2e/install/nodes.sh | nodes | /server/nodes | XCP's own servers (nodes), mutual TLS. |
| Server groups | P1 | NOT IMPLEMENTED | - | - | - | - |
| Server credentials | P0 | IMPLEMENTED | internal/nodes/pki.go | nodes | - | Certificates, no passwords. |
| Server connection testing and availability | P0 | IMPLEMENTED | nodes (Check, CheckAll, Online) | nodes | /server/nodes/{id}/check | - |
| Server capacity | P1 | PARTIALLY IMPLEMENTED | internal/serverinfo, internal/stats | - | /server/status | Shown, not used to place new accounts. |
| Automatic account creation | P0 | IMPLEMENTED | service.go (provisionJob -> accounts.Create -> agent) | accounts, jobs | - | Store orders always go to the main server, never a node. |
| Automatic suspension and unsuspension | P0 | IMPLEMENTED | renewals.go:467 and renewed(); TestRenewalsSuspendAndRenewLifts | subscriptions, accounts | - | An admin's own suspension is never lifted by a payment. |
| Automatic termination | P1 | IMPLEMENTED | invoices.go (terminateLapsed) | subscriptions, accounts | - | Off unless the admin sets the days. |
| Account password changes | P0 | IMPLEMENTED | internal/accounts | logins | PUT /accounts/{id}/password | - |
| Package upgrades and downgrades | P0 | IMPLEMENTED | movePackage | accounts.package_id | - | - |
| Usage synchronisation | P1 | IMPLEMENTED | internal/resources, internal/logd | resource_usage | /accounts/{id}/resources, /accounts/{id}/usage-history | Local and nodes; no external panels. |
| Server-specific product configuration | P2 | NOT IMPLEMENTED | - | - | - | - |
| Manual provisioning | P0 | IMPLEMENTED | internal/accounts (Create) | accounts | POST /accounts | - |
| Provisioning error handling and logs | P0 | IMPLEMENTED | needs_attention + Retry; jobs log; audit | orders, jobs, audit_log | POST /billing/orders/{id}/retry | - |
| cPanel/WHM provisioning | P0 | NOT IMPLEMENTED | only a backup importer (internal/importer) | - | - | XCP is the control panel itself; it does not drive other panels. |
| DirectAdmin provisioning | P0 | NOT IMPLEMENTED | only a backup importer | - | - | - |
| Plesk provisioning | P0 | NOT IMPLEMENTED | - | - | - | No Plesk importer either. |
| MyOwnFreeHost reseller accounts | P2 | IMPLEMENTED | internal/mofh; test/e2e/install/mofh.py | mofh_* | /mofh/* | Admin feature, not connected to the store. |
| Adapter architecture for other platforms | P0 | NOT IMPLEMENTED | the agent gRPC API is the only target | - | - | No server-module interface for VPS, cloud or other panels. |
| XCP as a server module for WHMCS and FOSSBilling | P1 | IMPLEMENTED | integrations/whmcs, integrations/fossbilling; whmcs.py, fossbilling.py | - | /accounts/* | The reverse direction: other billing systems provision XCP. |

## M7 Domains

| Feature | Priority | Status | Evidence | Tables | Endpoints | Missing or problem |
|---|---|---|---|---|---|---|
| Domain availability search | P0 | IMPLEMENTED | domains.go (RDAP); TestRDAPRefusesLocalServers | - | GET /store/domains/search | - |
| Domain registration | P0 | PARTIALLY IMPLEMENTED | registrar.go (Namecheap); TestDomainRegistrar | domain_registrations | POST /store/domain-orders | One registrar, tested against a fake only; manual registration otherwise. |
| Domain transfers | P0 | NOT IMPLEMENTED | Registrar interface has Register and Renew only | - | - | - |
| Domain renewals | P0 | PARTIALLY IMPLEMENTED | domainRenewals | domain_registrations, orders | - | Invoices and registrar renewal; not tried against a live registrar. |
| Domain pricing and TLD management | P0 | IMPLEMENTED | SetDomainPrice | domain_prices | /billing/domain-prices | One price per TLD per year. |
| Registration periods | P1 | IMPLEMENTED | DomainOrderInput.Years | orders.years | POST /store/domain-orders | - |
| Nameserver management | P0 | NOT IMPLEMENTED | - | - | - | At the registrar. |
| DNS management | P0 | IMPLEMENTED | internal/zones, internal/dnsrr | dns_* | /dns/* | For domains hosted on XCP. |
| WHOIS contact management | P1 | NOT IMPLEMENTED | - | - | - | - |
| EPP/auth codes | P1 | NOT IMPLEMENTED | - | - | - | - |
| Domain lock and privacy | P1 | NOT IMPLEMENTED | - | - | - | - |
| Expiry tracking | P0 | IMPLEMENTED | domain_registrations.expires_at | domain_registrations | GET /billing/domain-registrations | Local record only. |
| Renewal reminders and invoicing | P0 | IMPLEMENTED | domainRenewals; remindInvoices | orders (kind=domain_renewal) | - | - |
| Registrar synchronisation and status | P1 | NOT IMPLEMENTED | - | - | - | The local expiry date is never checked against the registrar. |
| Manual domain management | P0 | IMPLEMENTED | MarkRegistered | domain_registrations | POST /billing/orders/{id}/registered | - |
| Several registrars through modules | P1 | PARTIALLY IMPLEMENTED | registrar.go (Go interface) | - | - | One module; adding one means changing core code. |

## M8 Support Tickets

| Feature | Priority | Status | Evidence | Tables | Endpoints | Missing or problem |
|---|---|---|---|---|---|---|
| Ticket creation, replies and history | P0 | IMPLEMENTED | internal/tickets; test/e2e/install/tickets.py | tickets, ticket_messages | /tickets, /tickets/{id}/messages | - |
| Departments | P1 | NOT IMPLEMENTED | migration 0080 | - | - | - |
| Assignment to staff | P1 | PARTIALLY IMPLEMENTED | tickets.handler_id | tickets | - | The owning reseller or the admins handle it; no assignment to one staff member. |
| Priority | P1 | NOT IMPLEMENTED | - | - | - | - |
| Statuses | P1 | PARTIALLY IMPLEMENTED | tickets.status, waiting flag | tickets | - | Open or closed, plus who it waits for. |
| Private internal notes | P1 | IMPLEMENTED | ticket_messages.note | ticket_messages | - | - |
| File attachments | P1 | NOT IMPLEMENTED | - | - | - | - |
| Search and filtering | P2 | NEEDS VERIFICATION | - | - | GET /tickets | Not reviewed in detail. |
| Notifications | P1 | PARTIALLY IMPLEMENTED | messages.NoticeTicketReply | notice_templates | - | The customer is emailed on a reply; staff are not emailed on new tickets. |
| Email-to-ticket | P1 | NOT IMPLEMENTED | - | - | - | - |
| Escalation | P1 | IMPLEMENTED | POST /tickets/{id}/escalate | tickets.escalated | /tickets/{id}/escalate | From a reseller to the admins. |
| Predefined replies | P2 | NOT IMPLEMENTED | - | - | - | - |
| Ticket reporting | P2 | NOT IMPLEMENTED | - | - | - | - |
| Closing and reopening | P1 | PARTIALLY IMPLEMENTED | POST /tickets/{id}/close | tickets.closed_at | /tickets/{id}/close | Reopening not verified. |
| Ticket history survives the account | P1 | BROKEN | migration 0080: account_id REFERENCES accounts ON DELETE CASCADE | tickets | - | Terminating an account deletes its whole support history. |

## M9 Customer Portal

| Feature | Priority | Status | Evidence | Tables | Endpoints | Missing or problem |
|---|---|---|---|---|---|---|
| Dashboard, services and hosting details | P0 | IMPLEMENTED | web/src/pages/DashboardPage.tsx, MyPlanPage.tsx | - | /me, /me/billing | The full control panel is the portal; one hosting service per login. |
| Profile and password management | P0 | IMPLEMENTED | PreferencesCard, /me/password | logins | /me/password | - |
| Two-factor authentication | P0 | IMPLEMENTED | internal/auth/totp.go, passkeys.go; passkeys.py | logins, recovery_codes | /me/2fa/*, /me/passkeys | TOTP and passkeys, recovery codes. |
| Invoices, credit and order history | P0 | IMPLEMENTED | BillingPage.tsx | orders, credit_ledger | /me/billing | - |
| New service ordering | P1 | PARTIALLY IMPLEMENTED | StorePage | - | - | Through the public store, as a new account. |
| Upgrade, downgrade, cancel | P0 | IMPLEMENTED | MyPlanPage.tsx | subscriptions | /me/billing/* | Downgrade at renewal only. |
| Domain registration and management | P1 | PARTIALLY IMPLEMENTED | domain orders; DNS pages | - | - | No nameservers, transfers, lock or EPP codes. |
| Support tickets | P0 | IMPLEMENTED | TicketsPage.tsx | tickets | /tickets | - |
| Knowledgebase | P1 | NOT IMPLEMENTED | - | - | - | Support links (internal/support links) point to outside pages. |
| Downloads | P2 | NOT IMPLEMENTED | - | - | - | - |
| Announcements | P1 | IMPLEMENTED | internal/announcements; announcements.py | announcements | /me/announcements | - |
| Quotes | P2 | NOT IMPLEMENTED | - | - | - | POST /store/quote is a price preview, not a sales quote. |
| Notification preferences | P2 | PARTIALLY IMPLEMENTED | /me/preferences | - | /me/preferences | Panel preferences; billing emails cannot be switched. |
| Mobile responsiveness | P1 | NEEDS VERIFICATION | Tailwind layout, collapsible sidebar | - | - | Not tested on a phone in this audit. |

## M10 Admin and Staff

| Feature | Priority | Status | Evidence | Tables | Endpoints | Missing or problem |
|---|---|---|---|---|---|---|
| Dashboard with revenue and counts | P0 | IMPLEMENTED | internal/billing (Summary, AlertCounts); DashboardPage | orders | GET /billing/summary | See the revenue findings in BROKEN_FUNCTIONALITY.md. |
| Pending orders, unpaid and overdue invoices | P0 | IMPLEMENTED | AlertCounts, Report | orders | /billing/orders, /billing/report | - |
| Server and provisioning overview | P0 | IMPLEMENTED | ServerPages, NodesPage, jobs | jobs, nodes | /server/jobs | - |
| Global search | P1 | IMPLEMENTED | internal/search | - | GET /search | - |
| Multiple administrators | P0 | IMPLEMENTED | logins.role=admin | logins | /staff | - |
| Role-based permissions | P0 | PARTIALLY IMPLEMENTED | roles admin, reseller, user, subuser; staff areas (migration 0069) | logins.staff_areas | /staff/{id} | Areas per staff login; no permission groups and no per-action permissions in billing. |
| Staff activity and login history | P0 | IMPLEMENTED | internal/audit (auth.login events) | audit_log, sessions | GET /audit | - |
| Admin two-factor authentication and policy | P0 | IMPLEMENTED | internal/auth/policy.go | logins | - | - |
| Bulk operations | P1 | PARTIALLY IMPLEMENTED | test/e2e/install/bulk.py | - | /accounts/bulk | For hosting accounts; none for invoices or orders. |

## M11 Automation

| Feature | Priority | Status | Evidence | Tables | Endpoints | Missing or problem |
|---|---|---|---|---|---|---|
| Scheduled tasks and job queue | P0 | IMPLEMENTED | internal/jobs (queue, scheduler, leases, lock keys) | jobs | /server/jobs | Expired leases are claimed again. |
| Recurring invoices, reminders, suspension, termination | P0 | IMPLEMENTED | renewals.go (renewalsFor) | orders, subscriptions | - | One daily run per store. |
| Per-account failure isolation in the daily billing run | P1 | BROKEN | internal/billing/renewals.go:466-492 | subscriptions | - | One account whose suspension keeps failing (an offline node, say) stops that store's suspensions, reminders and terminations for everyone. |
| Automatic payment collection | P1 | NOT IMPLEMENTED | - | - | - | No saved payment methods. |
| Domain expiry synchronisation | P1 | NOT IMPLEMENTED | - | - | - | - |
| Currency rate synchronisation | P2 | NOT IMPLEMENTED | - | - | - | - |
| Retry failed operations | P0 | IMPLEMENTED | jobs MaxAttempts, Permanent errors, admin retry | jobs | POST /server/jobs/{id}/retry | - |
| Idempotency and duplicate execution prevention | P0 | IMPLEMENTED | EnqueueOptions{LockKey, Unique}; stripe_events | jobs, stripe_events | - | Renewal invoice creation is the exception (see M4). |
| Job failure notifications | P1 | NOT IMPLEMENTED | - | - | - | A job that fails for good alerts nobody. |
| Configurable schedules | P2 | PARTIALLY IMPLEMENTED | settings: days before, grace days, termination days | settings | /billing/settings | Run times are fixed. |

## M12 Email and Notifications

| Feature | Priority | Status | Evidence | Tables | Endpoints | Missing or problem |
|---|---|---|---|---|---|---|
| SMTP configuration | P0 | IMPLEMENTED | internal/messages/smtp.go | settings | /messages/test | - |
| Email templates and variables | P1 | PARTIALLY IMPLEMENTED | internal/messages/notices.go | message_templates, notice_templates | /messages/notices/{kind} | Account notices and welcome are templates; every billing email is fixed English text in Go. |
| Order, invoice, payment, renewal, suspension and termination emails | P0 | IMPLEMENTED | TestCustomerEmails; renewals.go; invoices.go | - | - | Plain text, English only. |
| Failed payment notifications | P1 | NOT IMPLEMENTED | - | - | - | - |
| Password reset emails | P0 | NOT IMPLEMENTED | - | - | - | See M1. |
| Bulk email | P1 | IMPLEMENTED | POST /messages/broadcast | - | /messages/broadcast | - |
| Email sending log | P1 | NOT IMPLEMENTED | service.go:111 (notify logs a warning only) | - | - | No record of what was sent to whom. |
| Delivery failure handling | P1 | NOT IMPLEMENTED | service.go:115 | - | - | A failed send is logged and dropped: no retry, no queue. |
| Other channels | P2 | PARTIALLY IMPLEMENTED | internal/webhooks | webhooks | /webhooks | Signed webhooks can feed Telegram, SMS and so on; no built-in channel. |

## M13 Security

| Feature | Priority | Status | Evidence | Tables | Endpoints | Missing or problem |
|---|---|---|---|---|---|---|
| Password hashing | P0 | IMPLEMENTED | internal/pwhash (Argon2id) | logins | - | - |
| Two-factor authentication | P0 | IMPLEMENTED | totp.go (replay protection), passkeys.go | logins | - | - |
| Role-based access and resource scoping | P0 | IMPLEMENTED | auth.Principal checks; seller scoping in billing (sellerOf) | - | - | Per-feature tests (resellers.py, staff.py, team.py, billing unit tests); no single suite covers every endpoint. |
| API authentication and restrictions | P0 | IMPLEMENTED | internal/auth/tokens.go (scope, IP allow list) | api_tokens | /me/tokens | - |
| Session management | P0 | IMPLEMENTED | sessions table (hashed tokens) | sessions | /me/sessions | - |
| CSRF protection | P0 | IMPLEMENTED | auth.CSRFToken; internal/httpapi | - | - | - |
| Rate limiting | P1 | PARTIALLY IMPLEMENTED | internal/auth/limiter.go; billing limit() | - | - | Logins and public store forms; not the API in general. |
| Account lockout | P0 | PARTIALLY IMPLEMENTED | limiter.go | - | - | Counters are in memory and reset when xcp-api restarts. |
| Secure password reset | P0 | NOT IMPLEMENTED | - | - | - | See M1. |
| Encrypted credential storage | P0 | IMPLEMENTED | internal/secretbox (gateway keys, order passwords, TOTP secrets) | - | - | - |
| Admin, customer and financial audit logs | P0 | IMPLEMENTED | internal/audit (hash chain, verify) | audit_log | /audit, /audit/verify | Deleting the newest entries leaves a valid shorter chain (documented in audit.go). |
| Security event monitoring | P1 | IMPLEMENTED | internal/logd (brute force), firewall, security centre | - | /server/firewall, /server/firewall/bans | - |
| Backup and recovery | P0 | IMPLEMENTED | internal/backups, system backups; sysbackup.py | backups | /server/backups/system | - |

## M14 Reports

| Feature | Priority | Status | Evidence | Tables | Endpoints | Missing or problem |
|---|---|---|---|---|---|---|
| Monthly and yearly revenue | P0 | IMPLEMENTED | reports.go; TestReportAndCSV | orders | GET /billing/report | - |
| Daily and weekly revenue | P2 | NOT IMPLEMENTED | - | - | - | - |
| Revenue by product | P1 | IMPLEMENTED | reports.go:111 | orders | /billing/report | - |
| Revenue by customer | P2 | NOT IMPLEMENTED | - | - | - | - |
| Revenue by payment gateway | P2 | PARTIALLY IMPLEMENTED | method in the invoices CSV | orders.method | /billing/invoices.csv | - |
| New and cancelled services | P1 | IMPLEMENTED | reports.go:154 | orders, subscription_cancellations | /billing/report | - |
| Customer retention | P2 | NOT IMPLEMENTED | - | - | - | - |
| Outstanding and overdue balances | P0 | IMPLEMENTED | reports.go:140 | orders | /billing/report | - |
| Invoice and transaction export (CSV) | P0 | IMPLEMENTED | InvoicesCSV | orders | /billing/invoices.csv | - |
| Refund reports | P1 | PARTIALLY IMPLEMENTED | refunded column in the monthly report | orders.refunded_at | /billing/report | Shown in the month the sale was paid, not the month of the refund. |
| Tax reports | P0 | IMPLEMENTED | tax by country | orders.tax_* | /billing/report | - |
| Domain and ticket reports | P2 | NOT IMPLEMENTED | - | - | - | - |
| PDF export | P2 | NOT IMPLEMENTED | - | - | - | - |
| Reports reconcile with invoices and payments | P0 | PARTIALLY IMPLEMENTED | renewals.go:888 (revenue) | orders | /billing/summary | Credit-paid amounts counted as revenue; refunds rewrite past months. |

## M15 Developer Framework

| Feature | Priority | Status | Evidence | Tables | Endpoints | Missing or problem |
|---|---|---|---|---|---|---|
| REST API with documentation | P0 | IMPLEMENTED | api/openapi.yaml (460 paths); ApiExplorerPage | - | /openapi.json | - |
| API tokens with scopes | P0 | IMPLEMENTED | tokens.go | api_tokens | /me/tokens | - |
| Webhooks with signatures, retries and delivery log | P0 | IMPLEMENTED | internal/webhooks (HMAC-SHA256, 6 attempts); webhooks.py | webhooks, webhook_deliveries | /webhooks/* | - |
| Plugin architecture | P1 | PARTIALLY IMPLEMENTED | internal/plugins (static pages in a sandboxed frame) | plugins | /server/plugins | No server-side code, so no payment, registrar or server modules as plugins. |
| Payment gateway modules | P0 | NOT IMPLEMENTED | - | - | - | See M5. |
| Hosting server modules | P0 | NOT IMPLEMENTED | - | - | - | See M6. |
| Domain registrar modules | P1 | PARTIALLY IMPLEMENTED | registrar.go | - | - | A Go interface inside the billing package. |
| Account hooks | P2 | IMPLEMENTED | internal/hooks; hooks.py | hooks | /server/hooks | Scripts run on account events. |
| Developer documentation | P1 | PARTIALLY IMPLEMENTED | docs/adr (200+ ADRs), integrations/*/README.md | - | - | No guide for writing a module. |
