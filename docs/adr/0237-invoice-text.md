# ADR-0237: The store's own words on invoices

- Status: accepted
- Date: 2026-12-29
- Feature: M4 invoice customisation (P2)

## Context

Invoices carried the seller's name, address and tax number, and the bank instructions, under fixed titles
("Invoice 12", "Proforma invoice"). Many countries want other words ("Tax invoice"), a numbering prefix, the
company number, or payment terms on the invoice.

## Decision

- A store's invoicing settings gain plain-text fields:
  - `invoice_title`, the word before the number (default Invoice);
  - `proforma_title`, the title of an unpaid invoice (default Proforma invoice);
  - `number_prefix`, put before the number: up to 12 letters, digits or `/ _ . -`;
  - `header`, up to 1000 characters, above the lines;
  - `footer`, up to 2000 characters, at the end.
  None may contain `<` or `>`, and the titles are one line.
- The invoice gains `title`, `header` and `footer`. The PDF and the invoice page both use them. A title is sent
  only when the store set one, so the page keeps its translated defaults otherwise.
- The fields sit with the other invoicing settings, for the admins' store and each reseller's.

## Consequences

- This is text in fixed places, not a layout editor: there is no HTML or CSS template, so nothing a store writes
  can inject markup into the page or the PDF.
  `shortcut: no layout or logo on the PDF; add a template when stores need their own layout.`
- The number itself stays the store's sequence; only its printed form changes.
