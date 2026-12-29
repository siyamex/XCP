# ADR-0246: Pages in tabs, a shorter menu and a marketplace

- Status: accepted
- Date: 2026-12-29
- Feature: ADM-DEV-03, UI

## Context

Pages had grown into long piles of cards: Server settings was 8,800 pixels high with 14 cards. The sidebar listed each card
as a link (14 under "Domains and websites") that only scrolled within the page. Search was there three times, sign-out
twice. Plugins could only be uploaded, the WHMCS and FOSSBilling modules were not mentioned in the panel at all, and there was
no guide for writing a plugin.

## Decision

- `Tabs` splits a long page. The tab is the address's `#hash`; each tab also lists the cards on it, so older links to a card open
  the right tab. A tab loads when first opened and then stays, so half-typed forms are kept.
- The sidebar has each page once. The home page and the search (Ctrl+K, now also `/`) still find every card.
- The marketplace (`/plugins`) has a catalog of plugins that is part of the release (`marketplace/plugins/`, embedded). They install
  through the same checks as an uploaded bundle. Admins and resellers download the billing modules there.
- New plugins come in by pull request; `docs/guides/plugins.md` and `CONTRIBUTING.md` say how.

## Alternatives

- A catalog fetched from a server of ours: updates without a release, but it needs signing, a host and a way to withdraw a
  plugin, and it makes every panel call home. It can be added when there are enough plugins.

## Consequences

- A new plugin reaches a server with the next panel update, not before.
- A reseller sees the marketplace without the plugins, as only admins install them.
