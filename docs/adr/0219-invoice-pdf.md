# ADR-0219: Invoice PDF files, downloaded and attached to emails

- Status: accepted
- Date: 2026-12-28
- Feature: M4 invoice PDF (P1)

## Context

An invoice was a web page the customer could print to PDF in the browser. No file was made, and the emails carried only a
link.

## Decision

- **The file**: `billing.InvoicePDF` writes the invoice as a PDF 1.4 file with the standard Helvetica fonts, in Go with no
  library: seller, buyer, dates, lines, discount, net, each tax with its rate (or the reverse-charge note), total, credit and
  part payments, what is left to pay and the bank instructions, and the payments and refunds. Long invoices go on to more A4
  pages. A paid invoice is "Invoice <number>"; an unpaid one is a "Proforma invoice".
- **Download**: `GET /store/orders/{id}/invoice.pdf`, public like the invoice page (the order id is the secret); the invoice
  page links to it.
- **Emails**: the store's emails about an invoice (new invoice, renewal, add-on and domain invoices, reminders, failed
  payment, hosting ready, renewal received) record the invoice (`billing_emails.order_id`). When the email is sent, the
  invoice's PDF as it is then is attached; a resent email gets the current file. The SMTP sender writes a
  `multipart/mixed` message when there are files.

## Consequences

- Text outside Latin-1 (and the euro sign) shows as "?": the standard PDF fonts carry no other characters.
  shortcut: no embedded font; embed one (such as DejaVu Sans) when stores sell in non-Latin scripts.
- No logo on the PDF.
