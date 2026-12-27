# Missing and partial features

Every feature from the audit that is not fully there, grouped by priority. Generated from FEATURE_COMPLETENESS.json.
P0 blocks running a hosting business, P1 is expected by most providers, P2 is nice to have.

Broken behaviour is described in detail in BROKEN_FUNCTIONALITY.md; how to build each item is in IMPLEMENTATION_ROADMAP.md.

## P0 (29)

| Module | Feature | Status | What is missing |
|---|---|---|---|
| M1 Customer and CRM | Email verification | NOT IMPLEMENTED | Store orders accept any email address; nothing confirms it. |
| M1 Customer and CRM | Password reset (self-service) | NOT IMPLEMENTED | A customer who forgets the password needs an admin or reseller (PUT /accounts/{id}/password). No reset email or token. |
| M1 Customer and CRM | Customer registration | PARTIALLY IMPLEMENTED | Only by buying a hosting package: the order creates the hosting account and its login. No sign-up without a purchase. |
| M1 Customer and CRM | Customer profile | PARTIALLY IMPLEMENTED | One JSON profile per hosting account: name, company, address, country, tax ID, phone. |
| M1 Customer and CRM | Customer payment history | PARTIALLY IMPLEMENTED | Payments are fields on the invoice row; no transactions table, one payment per invoice. |
| M1 Customer and CRM | Tax identification | PARTIALLY IMPLEMENTED | Stored and printed, never validated (no VIES); any value triggers the EU reverse charge. |
| M1 Customer and CRM | Self-service account management | PARTIALLY IMPLEMENTED | Profile, password, 2FA, plan, invoices yes; email change, password reset, contacts no. |
| M10 Admin and Staff | Role-based permissions | PARTIALLY IMPLEMENTED | Areas per staff login; no permission groups and no per-action permissions in billing. |
| M12 Email and Notifications | Password reset emails | NOT IMPLEMENTED | See M1. |
| M13 Security | Secure password reset | NOT IMPLEMENTED | See M1. |
| M13 Security | Account lockout | PARTIALLY IMPLEMENTED | Counters are in memory and reset when xcp-api restarts. |
| M14 Reports | Reports reconcile with invoices and payments | PARTIALLY IMPLEMENTED | Credit-paid amounts counted as revenue; refunds rewrite past months. |
| M15 Developer Framework | Payment gateway modules | NOT IMPLEMENTED | See M5. |
| M15 Developer Framework | Hosting server modules | NOT IMPLEMENTED | See M6. |
| M3 Orders and Checkout | Existing customer checkout | PARTIALLY IMPLEMENTED | A second hosting service creates a second account and a second login. |
| M4 Billing and Invoicing | VAT | PARTIALLY IMPLEMENTED | Reverse charge without VAT number validation; no regional or compound taxes. |
| M4 Billing and Invoicing | Refund management | PARTIALLY IMPLEMENTED | Full refunds only (card, PayPal or credit). A partial refund made at Stripe is only noted. |
| M4 Billing and Invoicing | Transaction management | PARTIALLY IMPLEMENTED | No transactions table: one payment per invoice, no history of attempts. |
| M4 Billing and Invoicing | No duplicate invoices for one period | PARTIALLY IMPLEMENTED | The open-invoice check runs outside the insert transaction and no unique index backs it; invoices do not record the period they cover. |
| M4 Billing and Invoicing | Immutable financial audit trail | PARTIALLY IMPLEMENTED | Events are chained, but invoice rows themselves are updated in place. |
| M5 Payment Gateways | Pluggable gateway architecture | NOT IMPLEMENTED | Adding a gateway means changing the billing package. |
| M6 Hosting and Servers | cPanel/WHM provisioning | NOT IMPLEMENTED | XCP is the control panel itself; it does not drive other panels. |
| M6 Hosting and Servers | DirectAdmin provisioning | NOT IMPLEMENTED | - |
| M6 Hosting and Servers | Plesk provisioning | NOT IMPLEMENTED | No Plesk importer either. |
| M6 Hosting and Servers | Adapter architecture for other platforms | NOT IMPLEMENTED | No server-module interface for VPS, cloud or other panels. |
| M7 Domains | Domain transfers | NOT IMPLEMENTED | - |
| M7 Domains | Nameserver management | NOT IMPLEMENTED | At the registrar. |
| M7 Domains | Domain registration | PARTIALLY IMPLEMENTED | One registrar, tested against a fake only; manual registration otherwise. |
| M7 Domains | Domain renewals | PARTIALLY IMPLEMENTED | Invoices and registrar renewal; not tried against a live registrar. |

## P1 (64)

| Module | Feature | Status | What is missing |
|---|---|---|---|
| M1 Customer and CRM | Customer data export (privacy) | NOT IMPLEMENTED | Backups export hosting data; no export of the personal and billing data held about a customer. |
| M1 Customer and CRM | Individual and company accounts | PARTIALLY IMPLEMENTED | A company name field only; no account type. |
| M1 Customer and CRM | Multiple contacts per customer | PARTIALLY IMPLEMENTED | Team logins give panel access; there are no billing contacts and no per-contact email routing. |
| M1 Customer and CRM | Customer activity history | PARTIALLY IMPLEMENTED | Admins filter the audit log; there is no per-customer timeline page. |
| M1 Customer and CRM | Customer service history | PARTIALLY IMPLEMENTED | One hosting service per account by design (subscriptions.account_id is the key). |
| M1 Customer and CRM | Customer data deletion and privacy workflow | PARTIALLY IMPLEMENTED | Termination deletes the account and cascades its tickets; invoices keep the buyer snapshot. No anonymisation or retention policy. |
| M10 Admin and Staff | Bulk operations | PARTIALLY IMPLEMENTED | For hosting accounts; none for invoices or orders. |
| M11 Automation | Per-account failure isolation in the daily billing run | BROKEN | One account whose suspension keeps failing (an offline node, say) stops that store's suspensions, reminders and terminations for everyone. |
| M11 Automation | Automatic payment collection | NOT IMPLEMENTED | No saved payment methods. |
| M11 Automation | Domain expiry synchronisation | NOT IMPLEMENTED | - |
| M11 Automation | Job failure notifications | NOT IMPLEMENTED | A job that fails for good alerts nobody. |
| M12 Email and Notifications | Failed payment notifications | NOT IMPLEMENTED | - |
| M12 Email and Notifications | Email sending log | NOT IMPLEMENTED | No record of what was sent to whom. |
| M12 Email and Notifications | Delivery failure handling | NOT IMPLEMENTED | A failed send is logged and dropped: no retry, no queue. |
| M12 Email and Notifications | Email templates and variables | PARTIALLY IMPLEMENTED | Account notices and welcome are templates; every billing email is fixed English text in Go. |
| M13 Security | Rate limiting | PARTIALLY IMPLEMENTED | Logins and public store forms; not the API in general. |
| M14 Reports | Refund reports | PARTIALLY IMPLEMENTED | Shown in the month the sale was paid, not the month of the refund. |
| M15 Developer Framework | Plugin architecture | PARTIALLY IMPLEMENTED | No server-side code, so no payment, registrar or server modules as plugins. |
| M15 Developer Framework | Domain registrar modules | PARTIALLY IMPLEMENTED | A Go interface inside the billing package. |
| M15 Developer Framework | Developer documentation | PARTIALLY IMPLEMENTED | No guide for writing a module. |
| M2 Products and Services | Product categories and groups | NOT IMPLEMENTED | The store is a flat list of packages. |
| M2 Products and Services | Setup fees | NOT IMPLEMENTED | Only by a manual invoice raised by hand. |
| M2 Products and Services | Configurable product options | NOT IMPLEMENTED | Add-ons are the nearest thing. |
| M2 Products and Services | Product visibility and hidden products | PARTIALLY IMPLEMENTED | On sale or not; no hidden-but-orderable-by-link. |
| M2 Products and Services | Downgrades | PARTIALLY IMPLEMENTED | At the next renewal only; no credit for the rest of the period. |
| M2 Products and Services | Non-hosting product types | PARTIALLY IMPLEMENTED | No generic product (licence, VPS, SSL certificate, service with a manual or module fulfilment). |
| M3 Orders and Checkout | Shopping cart with several products | NOT IMPLEMENTED | One package per order; a domain is a separate order. |
| M3 Orders and Checkout | Domain registration with hosting (one order) | NOT IMPLEMENTED | Two orders and two payments. |
| M3 Orders and Checkout | Domain transfer with hosting | NOT IMPLEMENTED | - |
| M3 Orders and Checkout | Manual order approval | NOT IMPLEMENTED | Paid orders always provision; only failures wait for a person. |
| M3 Orders and Checkout | Fraud verification | NOT IMPLEMENTED | Only rate limits on the public form. |
| M3 Orders and Checkout | Domain search during checkout | PARTIALLY IMPLEMENTED | Search exists for the domain order, not inside the hosting order. |
| M3 Orders and Checkout | Terms and conditions acceptance | PARTIALLY IMPLEMENTED | A link is shown; acceptance is not a checkbox and is not recorded. |
| M4 Billing and Invoicing | Invoice editing | NOT IMPLEMENTED | An unpaid invoice can be cancelled and raised again, not edited. |
| M4 Billing and Invoicing | Partial payments | NOT IMPLEMENTED | Credit can cover part; the rest is one payment. |
| M4 Billing and Invoicing | Payment reconciliation | NOT IMPLEMENTED | Nothing compares the gateways' records with the invoices. |
| M4 Billing and Invoicing | Payment failures and retries | NOT IMPLEMENTED | No saved payment methods, so nothing to retry; a failed checkout leaves the invoice open. |
| M4 Billing and Invoicing | Invoice PDF | PARTIALLY IMPLEMENTED | A printable page saved as PDF by the browser; no PDF file is generated or attached to emails. |
| M4 Billing and Invoicing | Multiple line items | PARTIALLY IMPLEMENTED | Manual, upgrade and add-on invoices only; renewals are one line. |
| M4 Billing and Invoicing | Multiple currencies | PARTIALLY IMPLEMENTED | The customer cannot choose a currency. |
| M4 Billing and Invoicing | Timezone and billing-date boundaries | NEEDS VERIFICATION | Dates are UTC; month-end cycle arithmetic (addCycle) not reviewed in this audit. |
| M5 Payment Gateways | Recurring or tokenised payments | NOT IMPLEMENTED | Every invoice is paid by hand. |
| M5 Payment Gateways | Failed payment handling | PARTIALLY IMPLEMENTED | No failed-payment notice to the customer. |
| M5 Payment Gateways | Gateway logs | PARTIALLY IMPLEMENTED | No request/response log per gateway. |
| M6 Hosting and Servers | Server groups | NOT IMPLEMENTED | - |
| M6 Hosting and Servers | Server capacity | PARTIALLY IMPLEMENTED | Shown, not used to place new accounts. |
| M7 Domains | WHOIS contact management | NOT IMPLEMENTED | - |
| M7 Domains | EPP/auth codes | NOT IMPLEMENTED | - |
| M7 Domains | Domain lock and privacy | NOT IMPLEMENTED | - |
| M7 Domains | Registrar synchronisation and status | NOT IMPLEMENTED | The local expiry date is never checked against the registrar. |
| M7 Domains | Several registrars through modules | PARTIALLY IMPLEMENTED | One module; adding one means changing core code. |
| M8 Support Tickets | Ticket history survives the account | BROKEN | Terminating an account deletes its whole support history. |
| M8 Support Tickets | Departments | NOT IMPLEMENTED | - |
| M8 Support Tickets | Priority | NOT IMPLEMENTED | - |
| M8 Support Tickets | File attachments | NOT IMPLEMENTED | - |
| M8 Support Tickets | Email-to-ticket | NOT IMPLEMENTED | - |
| M8 Support Tickets | Assignment to staff | PARTIALLY IMPLEMENTED | The owning reseller or the admins handle it; no assignment to one staff member. |
| M8 Support Tickets | Statuses | PARTIALLY IMPLEMENTED | Open or closed, plus who it waits for. |
| M8 Support Tickets | Notifications | PARTIALLY IMPLEMENTED | The customer is emailed on a reply; staff are not emailed on new tickets. |
| M8 Support Tickets | Closing and reopening | PARTIALLY IMPLEMENTED | Reopening not verified. |
| M9 Customer Portal | Knowledgebase | NOT IMPLEMENTED | Support links (internal/support links) point to outside pages. |
| M9 Customer Portal | New service ordering | PARTIALLY IMPLEMENTED | Through the public store, as a new account. |
| M9 Customer Portal | Domain registration and management | PARTIALLY IMPLEMENTED | No nameservers, transfers, lock or EPP codes. |
| M9 Customer Portal | Mobile responsiveness | NEEDS VERIFICATION | Not tested on a phone in this audit. |

## P2 (31)

| Module | Feature | Status | What is missing |
|---|---|---|---|
| M1 Customer and CRM | Multiple addresses | NOT IMPLEMENTED | One address per account. |
| M1 Customer and CRM | Customer groups | NOT IMPLEMENTED | No groups, no group pricing or discounts. |
| M1 Customer and CRM | Custom customer fields | NOT IMPLEMENTED | - |
| M1 Customer and CRM | Duplicate customer detection | NOT IMPLEMENTED | Only username and domain uniqueness. |
| M11 Automation | Currency rate synchronisation | NOT IMPLEMENTED | - |
| M11 Automation | Configurable schedules | PARTIALLY IMPLEMENTED | Run times are fixed. |
| M12 Email and Notifications | Other channels | PARTIALLY IMPLEMENTED | Signed webhooks can feed Telegram, SMS and so on; no built-in channel. |
| M14 Reports | Daily and weekly revenue | NOT IMPLEMENTED | - |
| M14 Reports | Revenue by customer | NOT IMPLEMENTED | - |
| M14 Reports | Customer retention | NOT IMPLEMENTED | - |
| M14 Reports | Domain and ticket reports | NOT IMPLEMENTED | - |
| M14 Reports | PDF export | NOT IMPLEMENTED | - |
| M14 Reports | Revenue by payment gateway | PARTIALLY IMPLEMENTED | - |
| M2 Products and Services | Trial products | NOT IMPLEMENTED | - |
| M2 Products and Services | Ordering restrictions | NOT IMPLEMENTED | No stock, one-per-customer or required-domain rules. |
| M2 Products and Services | Product bundles | NOT IMPLEMENTED | - |
| M2 Products and Services | Custom product fields | NOT IMPLEMENTED | - |
| M2 Products and Services | Custom pricing per customer | PARTIALLY IMPLEMENTED | No per-customer price override. |
| M3 Orders and Checkout | Order modification | NOT IMPLEMENTED | - |
| M4 Billing and Invoicing | Exchange rate management | NOT IMPLEMENTED | - |
| M4 Billing and Invoicing | Late payment fees | NOT IMPLEMENTED | - |
| M4 Billing and Invoicing | Invoice customisation | PARTIALLY IMPLEMENTED | No template editor. |
| M4 Billing and Invoicing | Billing cycle change | NEEDS VERIFICATION | Not traced end to end from the client area. |
| M5 Payment Gateways | Local payment gateways | NOT IMPLEMENTED | - |
| M6 Hosting and Servers | Server-specific product configuration | NOT IMPLEMENTED | - |
| M8 Support Tickets | Predefined replies | NOT IMPLEMENTED | - |
| M8 Support Tickets | Ticket reporting | NOT IMPLEMENTED | - |
| M8 Support Tickets | Search and filtering | NEEDS VERIFICATION | Not reviewed in detail. |
| M9 Customer Portal | Downloads | NOT IMPLEMENTED | - |
| M9 Customer Portal | Quotes | NOT IMPLEMENTED | POST /store/quote is a price preview, not a sales quote. |
| M9 Customer Portal | Notification preferences | PARTIALLY IMPLEMENTED | Panel preferences; billing emails cannot be switched. |
