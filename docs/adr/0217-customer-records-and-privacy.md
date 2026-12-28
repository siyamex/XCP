# ADR-0217: Customer type, billing contacts, history, data export and forgetting

- Status: accepted
- Date: 2026-12-28
- Feature: M1 customer data export, individual and company accounts, multiple contacts, customer activity history,
  data deletion and privacy workflow (P1)

## Context

A customer's billing details were a name and address. Only the one email address got billing emails. To see what happened
to a customer an admin read the audit log, the orders and the tickets apart. There was no way for a customer to take their
data, and nothing ever took a gone customer's name off old invoices.

## Decision

- **Type**: the billing details say whether the customer is an individual or a company (or nothing). The invoice keeps it.
- **Billing contacts**: up to 5 more addresses in the billing details get a copy of every billing email sent to the
  customer, each logged as its own email. Invoices do not keep the list.
- **History** (`GET /billing/accounts/{id}/timeline`, admins): invoices, payments and refunds, credit, emails, tickets and
  the account's audit events, newest first, at most 300.
- **Data export** (`GET /billing/accounts/{id}/export` for admins, `GET /me/billing/export` for the customer): one JSON file
  with the billing details, subscription, every invoice with its payments, credit, the emails sent, the switched-off email
  kinds, and tickets with their messages but not staff notes.
- **Forgetting** (`POST /billing/privacy/erase`, admins, by email): refused while an account still uses the address. Orders
  and unpaid invoices lose the email, username, name and address; numbered invoices lose the email and username; the
  emails sent to the address and its email choices are deleted.
- **Retention** (store settings `privacy.retention_years`, 5 to 30, 0 off): the daily run takes the name and address off
  numbered invoices of customers whose account is gone, that many years after payment, keeping the country, region and
  type for tax reports, and deletes stored emails older than that. The invoice trail trigger now lets the buyer change
  only together with `anonymised` going from 0 to 1, and never back.

## Consequences

- The audit log is a hash chain and is not rewritten: it names account and order ids, and the IP addresses of requests.
- "One hosting service per customer" stays: a customer with two services has two accounts (the audit's service history item).
- Reseller stores: forgetting is the admin's; a reseller's store applies its own retention.
