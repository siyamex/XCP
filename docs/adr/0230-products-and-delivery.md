# ADR-0230: Products that are not hosting, delivered by hand or by a module

- Status: accepted
- Date: 2026-12-29
- Feature: M2 non-hosting product types (P1)

## Context

The store sold hosting packages and add-ons that raise a package's limits. A host could not sell a licence, an SSL
certificate, a managed service or a VPS: nothing told staff to deliver it, and no module could set it up.

## Decision

- An add-on has a **delivery** (`fulfil`):
  - empty: limits only, as before;
  - `manual`: staff deliver it;
  - `module`: a signed HTTPS bridge delivers it. The signing and URL rules are the same as the gateway and
    registrar bridges (ADR-0210, ADR-0211). The secret is at least 16 characters, sealed, kept when left empty,
    and never shown to buyers, as is the address.
  A delivered product may add no limits.
- The customer's copy (`account_addons`) records the delivery, its state (`pending`, `done`, `failed`), the
  last error, and `detail`, which is what the customer is given.
- When it is first paid, whether ordered with hosting or bought later, `startFulfil` runs in the same
  transaction:
  - manual: the copy is set pending and `service.pending` is emitted to webhooks;
  - module: a `billing.fulfil` job is queued with `create`.
  A paid renewal queues `renew`. An end, whether stopped or unpaid, queues `terminate`.
- The module's answer `{"detail"}` is stored (up to 2000 characters) and shown on the customer's plan page. A
  failed `create` is marked failed and not retried on its own.
- Staff see **To deliver** on the billing orders tab: pending manual products and failed module calls. They
  either mark a manual product delivered, with what the customer is given, or call the module again
  (`POST /billing/deliveries/{id}`).

## Consequences

- Products are sold to customers who have a hosting account: an add-on needs an account.
  `shortcut: no product without an account; a standalone product needs a customer record apart from accounts.`
- Ending a manual product only emits nothing beyond its state change. Staff revoke it themselves.
- Migration 0138. The modules guide documents the protocol.
