# ADR-0249: Credit notes

Status: accepted (2026-12-30)

## Decision

- Every refund gets a credit note number, counted per seller without gaps, in the same transaction as the payment row.
- Refunds made before the upgrade are numbered in the order they were made. For that one step the migration takes away the trigger that keeps payments append-only, and puts it back.
- The credit note is a PDF made when it is opened, from the payment and its invoice, with the same seller and buyer details as the invoice.
- There is no debit note of its own: a manual invoice does the same.
