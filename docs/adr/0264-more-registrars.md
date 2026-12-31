# ADR-0264: More built-in registrars, and one place to connect them

Status: accepted (2026-12-31)

## Context

Namecheap was the only registrar XCP spoke to itself. Any other needed a bridge
(ADR-0211), which a small host cannot write. The registrar form was also hidden
among tax and invoice settings.

## Decision

- Name.com, Openprovider, Porkbun and Spaceship are built in, written from
  their published API descriptions. They share one JSON client
  (`internal/billing/registrar_apis.go`).
- Auto-renewal is off at the registrar: XCP renews a domain when its renewal is
  paid. Porkbun's transfers are the exception, as it cannot be set before the
  domain arrives.
- Porkbun is asked for a price first (a dry run) and sells one year at a time,
  so an order for more is refused before the client pays.
- Spaceship works on an order after it answers: XCP waits up to two minutes. A
  registration still not done then needs the admin's attention.
- An order the registrar refuses is not retried, as before (ADR-0177).
- The marketplace has a tab with the registrars and payment companies, which
  are in use, and the registrar's form.

## Consequences

- They were tested against stand-in servers, not real accounts.
- Porkbun's API has no lock, privacy or transfer code: those stay on its site.
- GoDaddy and ResellerClub are left out: their full API descriptions could not
  be read. A bridge still reaches them.
- Registrars for some TLDs (ADR-0224) are still bridges only.
