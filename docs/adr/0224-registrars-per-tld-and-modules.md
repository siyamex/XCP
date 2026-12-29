# ADR-0224: Registrars for some TLDs, and a guide to writing modules

- Status: accepted
- Date: 2026-12-29
- Feature: M7 several registrars through modules; M15 plugin architecture, domain registrar modules, developer documentation (P1)

## Context

A store had one registrar. A host selling a country TLD that its main registrar does not carry (.mv, say) had to register those
by hand. The registrar bridge (ADR-0211) already let any registrar be added without a new XCP, but only as the one registrar.
How to write a module (a payment gateway bridge, a registrar bridge, a webhook receiver, a server hook) was spread over ADRs.

## Decision

- The admins' store keeps its main registrar and adds up to ten **registrars for some TLDs**: each a registrar bridge with a
  name, an address, a shared secret (sealed, kept when left empty) and the TLDs it takes. A TLD belongs to one of them only.
- A domain bought here goes to the bridge of its TLD, else the main registrar, for its registration, renewal and transfer, and
  is recorded at `bridge:<name>`. Its name servers, lock, privacy, transfer code, holder and the daily check (ADR-0223) go to
  the registrar it is recorded at. A bridge removed from the settings leaves its domains to be managed by hand (`409 by_hand`).
- `docs/guides/modules.md` is the guide for writing modules: the signing, every action of both bridges with its answer, webhooks,
  server hooks, and a minimal registrar bridge in Python.

Modules stay out of the process on purpose: XCP loads no code, so a module cannot read the database, the master key or other
customers' data, and a broken module cannot take the panel down. This is the plugin architecture; payment, registrar, event and
account modules are covered. Modules that provision non-hosting products come with those products.

## Consequences

- Resellers cannot set registrars, as before: domains are sold by the admins' store.
- The main registrar can be Namecheap or a bridge; the per-TLD ones are bridges only.
