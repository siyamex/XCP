# ADR-0212: Regional and compound taxes

- Status: accepted
- Date: 2026-12-28
- Feature: M4 VAT: regional and compound taxes (P0)

## Context

Tax rules were one rate per buyer country (ADR-0170). That does not cover:

- Canada: GST everywhere, plus PST or QST in some provinces. Prince Edward Island used to charge its PST on top of the GST.
- The US: state and local sales tax.
- India: different taxes for inside and outside the seller's state.

## Decision

A tax rule can now:

- be for **one region** of a country. The region is matched, ignoring case, against the buyer's profile region (state or province, as
  the buyer writes it). A region's rule beats its country's rule, which beats `*`.
- add a **second tax** (`name2`, `bp2`). It is charged on the net, or, with `compound`, on the net plus the first tax.

How the amounts are worked out:

- **Prices before tax:** each tax is rounded on its own base.
- **Prices including tax:** the net is taken out of the price with the combined rate. The first tax is rounded on the net, and the
  second tax is what is left, so the parts always add up to the price.
- A rule without a second tax is worked out exactly as before.

How the second tax is stored and shown:

- `orders.tax_minor` stays the whole tax, so every total, report and refund stays right without change.
- The second tax's part is kept in `tax2_name`, `tax2_bp` and `tax2_minor` (migration 0126). These are frozen on a numbered invoice,
  like the other amounts (ADR-0209).
- The invoice shows two tax lines.
- The report's tax table has a line per tax, both on the same net.
- The CSV has `tax2_name`, `tax2_rate` and `tax2` columns.
- Refunds take the second tax back in proportion.

## Consequences

- Rates are in basis points, so 9.975% (Quebec's QST) is entered as 9.98%. Finer rates would need a new unit.
- At most two taxes per rule. No US address-level (ZIP+4) rates and no tax service (Avalara, TaxJar): the admin enters the rates
  that apply to them.
- The EU reverse charge works as before. A rule with a second tax is not expected in the EU.
