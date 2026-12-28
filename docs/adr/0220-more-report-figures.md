# ADR-0220: More report figures and the report as a PDF

- Status: accepted
- Date: 2026-12-28
- Feature: M14 daily and weekly revenue, revenue by customer, customer retention, domain and ticket reports, PDF export,
  revenue by payment gateway (P2)

## Context

The report (ADR-0173) gave months, packages, tax, what is owed and MRR. It did not show shorter periods, who paid, how they
paid, whether customers stay, or anything about domains and support. It could be exported only as the invoices CSV.

## Decision

`GET /billing/insights?from&to` (admins and the billing staff area), for the admins' store, over the same time as the report:

- **By day** (for up to 93 days) and **by week** (the Monday it starts): invoices paid, less what was refunded of each.
- **By customer**: the 50 accounts (or, without an account, email addresses) that paid most.
- **By way of paying**: payments and refunds recorded in the time per method (stripe, paypal, a gateway's id, bank, cash,
  credit, ...), from the payments record (ADR-0203).
- **Retention**: by month of the first paid order, the new customers and how many have a renewing service today.
- **Domains**: registered, transferred in and renewed in the time; active and running out within 30 days now.
- **Tickets**: the admins' tickets opened and closed in the time, open now, and opened by priority.

`GET /billing/report.pdf?from&to` writes the report and these figures as a PDF file, with the PDF writer of ADR-0219.

## Consequences

- "Paid, less refunds" counts a refund against the invoice's own day; the monthly report counts it in the refund's month,
  as a tax return needs. The two can differ for a period that ends between a payment and its refund.
- Payments made before ADR-0203 have no payment record and are missing from "by way of paying".
