# Missing and partial features

Every feature from the audit that is not fully there, grouped by priority. Generated from FEATURE_COMPLETENESS.json.
P0 blocks running a hosting business, P1 is expected by most providers, P2 is nice to have.

Broken behaviour is described in detail in BROKEN_FUNCTIONALITY.md; how to build each item is in IMPLEMENTATION_ROADMAP.md.

## P0 (29)

| Module | Feature | Status | What is missing |
|---|---|---|---|
| M1 Customer and CRM | Email verification | DONE | ADR-0206: confirmation link; change of address needs the password. Store orders do not send a link yet. |
| M1 Customer and CRM | Password reset (self-service) | DONE | ADR-0205: mailed link, one hour, once; all sessions end. |
| M1 Customer and CRM | Customer registration | PARTIALLY IMPLEMENTED | Only by buying a hosting package: the order creates the hosting account and its login. No sign-up without a purchase. |
| M1 Customer and CRM | Customer profile | PARTIALLY IMPLEMENTED | One JSON profile per hosting account: name, company, address, country, tax ID, phone. |
| M1 Customer and CRM | Customer payment history | DONE | ADR-0203: payments table, each payment and refund with method and reference. |
| M1 Customer and CRM | Tax identification | DONE | ADR-0203 B5: VIES check before the reverse charge. |
| M1 Customer and CRM | Self-service account management | PARTIALLY IMPLEMENTED | Email change and password reset done (ADR-0205/0206); billing contacts no (sub-users, ADR-0069, cannot use billing). |
| M10 Admin and Staff | Role-based permissions | DONE | ADR-0208: billing desk, refunds and credit, store settings as separate staff areas. No named permission groups. |
| M12 Email and Notifications | Password reset emails | DONE | ADR-0205. |
| M13 Security | Secure password reset | DONE | ADR-0205: hashed single-use token, rate limited, no account probing. |
| M13 Security | Account lockout | DONE | ADR-0204 B9: locks kept in the database across restarts. |
| M14 Reports | Reports reconcile with invoices and payments | DONE | ADR-0203: revenue from payments, credit excluded; refunds dated when made. |
| M15 Developer Framework | Payment gateway modules | DONE | ADR-0210: signed gateway bridge, any language. |
| M15 Developer Framework | Hosting server modules | NOT IMPLEMENTED | See M6. |
| M3 Orders and Checkout | Existing customer checkout | DONE | ADR-0207: a signed-in order links the new account to the login; switch between accounts. |
| M4 Billing and Invoicing | VAT | DONE | VIES (ADR-0203), regional and compound taxes (ADR-0212). |
| M4 Billing and Invoicing | Refund management | DONE | ADR-0203: part refunds, back the way it came, rest to credit. |
| M4 Billing and Invoicing | Transaction management | DONE | ADR-0203: payments table. |
| M4 Billing and Invoicing | No duplicate invoices for one period | PARTIALLY IMPLEMENTED | ADR-0203 B4: checked inside the write transaction; no unique index, no period column. |
| M4 Billing and Invoicing | Immutable financial audit trail | DONE | ADR-0209: triggers freeze numbered invoices; payments append-only. |
| M5 Payment Gateways | Pluggable gateway architecture | DONE | ADR-0210. |
| M6 Hosting and Servers | cPanel/WHM provisioning | NOT IMPLEMENTED | XCP is the control panel itself; it does not drive other panels. |
| M6 Hosting and Servers | DirectAdmin provisioning | NOT IMPLEMENTED | - |
| M6 Hosting and Servers | Plesk provisioning | NOT IMPLEMENTED | No Plesk importer either. |
| M6 Hosting and Servers | Adapter architecture for other platforms | NOT IMPLEMENTED | Still open; the ADR-0210 bridge protocol is the intended pattern. |
| M7 Domains | Domain transfers | DONE | ADR-0211; completion marked by hand. |
| M7 Domains | Nameserver management | DONE | ADR-0211: admin and owning customer, at the registrar. |
| M7 Domains | Domain registration | PARTIALLY IMPLEMENTED | Namecheap and any registrar through a bridge (ADR-0211); still tested against fakes only. |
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
| M1 Customer and CRM | Multiple addresses | DONE | ADR-0231: up to 5 saved addresses per customer. |
| M1 Customer and CRM | Customer groups | DONE | ADR-0231: groups with a discount on renewals and add-ons. |
| M1 Customer and CRM | Custom customer fields | DONE | ADR-0231: up to 10 store-defined fields on the customer record. |
| M1 Customer and CRM | Duplicate customer detection | DONE | ADR-0231: same email, phone, tax ID, or name and postcode. |
| M11 Automation | Currency rate synchronisation | DONE | ADR-0228: nightly ECB sync. |
| M11 Automation | Configurable schedules | DONE | ADR-0232: the admin moves or stops any scheduled job. |
| M12 Email and Notifications | Other channels | DONE | ADR-0233: Slack, Discord and Telegram messages. No SMS. |
| M14 Reports | Daily and weekly revenue | DONE | ADR-0220. |
| M14 Reports | Revenue by customer | DONE | ADR-0220. |
| M14 Reports | Customer retention | DONE | ADR-0220. |
| M14 Reports | Domain and ticket reports | DONE | ADR-0220. |
| M14 Reports | PDF export | DONE | ADR-0220. |
| M14 Reports | Revenue by payment gateway | DONE | ADR-0220. |
| M2 Products and Services | Trial products | DONE | ADR-0215. |
| M2 Products and Services | Ordering restrictions | DONE | ADR-0215: stock, one per customer, required domain. |
| M2 Products and Services | Product bundles | DONE | ADR-0238: a package with add-ons and a hidden coupon. |
| M2 Products and Services | Custom product fields | DONE | ADR-0215. |
| M2 Products and Services | Custom pricing per customer | DONE | ADR-0231: an own renewal price per subscription. |
| M3 Orders and Checkout | Order modification | DONE | ADR-0236: package, cycle or price of an unpaid hosting order. |
| M4 Billing and Invoicing | Exchange rate management | DONE | ADR-0228. |
| M4 Billing and Invoicing | Late payment fees | DONE | ADR-0216. |
| M4 Billing and Invoicing | Invoice customisation | DONE | ADR-0237: titles, number prefix, header and footer. No layout editor. |
| M4 Billing and Invoicing | Billing cycle change | DONE | ADR-0231: the customer picks another cycle from the next renewal. |
| M5 Payment Gateways | Local payment gateways | DONE | ADR-0210: signed gateway bridge; guide in docs/guides/modules.md. |
| M6 Hosting and Servers | Server-specific product configuration | DONE | ADR-0227: a package's server group. |
| M8 Support Tickets | Predefined replies | DONE | ADR-0213. |
| M8 Support Tickets | Ticket reporting | DONE | ADR-0213. |
| M8 Support Tickets | Search and filtering | DONE | ADR-0213. |
| M9 Customer Portal | Downloads | DONE | ADR-0234: files for every customer, a package's or an add-on's. |
| M9 Customer Portal | Quotes | DONE | ADR-0235: staff quote, the customer accepts and it becomes an invoice. |
| M9 Customer Portal | Notification preferences | DONE | ADR-0214: customers switch optional billing emails off. |
