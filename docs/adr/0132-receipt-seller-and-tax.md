# ADR-0132: Seller and tax on receipts

- Status: accepted
- Date: 2026-12-16
- Feature: ADM-DEV-05, after ADR-0131

## Decision

- The admin saves a **seller block** with the Stripe settings: name, address, tax number, tax name (VAT, GST, ...) and one **tax rate** in basis points.
- **Prices include the tax** (the usual way for shop prices to a consumer). A receipt shows the part of the amount that is tax, rounded to the nearest
  minor unit (500 at 20% shows 83), and the net.
- **A paid order keeps the seller block of the day it was paid** (`orders.seller`, a JSON copy made in the same transaction that numbers it). Changing the
  address or the rate later never alters an old receipt.

## Not done

- One rate for everything: **no per-country rates, no reverse charge, no VAT-ID check, no tax collected by Stripe (Stripe Tax is not used)**. Stripe is
  still asked for the full price.
- No customer name or address on the receipt; the buyer is the email on the order.
- This is the common content of an invoice but I did not check any country's rules; whether it is a valid tax invoice where you sell is for you or
  your accountant to confirm.
- Orders paid before this change have no seller block (their receipts show none) and no tax.
- Unit-tested (validation, rounding, an old receipt unchanged by a later save, a save without a seller block keeps the saved one); not run in the
  VM e2e or a browser.
