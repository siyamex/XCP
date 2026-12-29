# ADR-0245: Warn when a domain does not point to the server

- Status: accepted
- Date: 2026-12-29
- Feature: USR-APP-01, USR-DOM-01

## Context

On the first real VPS a customer installed WordPress on a domain with no DNS record. The job succeeded, the panel
linked to the site, and the browser could not open it. Nothing in the panel said why. AutoSSL already knew: it
skips such domains with the reason.

## Decision

- `GET /domains/{id}/pointing` looks the name up with the check AutoSSL uses (node accounts: against the node's
  public address) and returns `here` and, if not, the reason.
- The app installer shows it for the chosen domain, with "Check again". Installing stays possible: people install
  before they move their DNS.
- The first step of "Getting started" is ticked once the main domain points here.

## Consequences

- A domain behind a proxy such as Cloudflare shows the warning although its site works, so the text says "may not".
- A node without a public address gives no warning, as there is nothing to compare with.
