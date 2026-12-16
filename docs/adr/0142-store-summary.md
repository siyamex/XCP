# ADR-0142: The store at a glance

- Status: accepted
- Date: 2026-12-16
- Feature: ADM-DEV-05, after ADR-0141

`GET /billing/summary` (admin) and a strip of tiles at the top of "Store and billing": received this month and in total (by currency), renewing and
suspended accounts, accounts ending within 7 days that did not cancel, orders needing attention, and paid domain orders waiting to be registered. The
last three are highlighted when above zero. Revenue is paid, numbered and **not refunded** orders; a refund made in the Stripe dashboard is not seen (ADR-0134),
and amounts of different currencies are shown side by side, never converted. Months are UTC. Unit-tested and seen in a browser on the laptop panel.
