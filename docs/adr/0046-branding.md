# ADR-0046: Branding is layered admin → reseller and recolours through CSS variables served from the panel

- Status: accepted
- Date: 2026-11-19
- Feature: ADM-UI-01 (white-label: logo, colours, product name, favicon, footer, login page, custom CSS; global and per reseller)

## Context

Hosts sell the panel under their own name, and resellers under theirs. The
panel's CSP allows styles and images from the panel itself only (and inline
styles only with the page's nonce), and the web app is one build for
everyone. Branding must fit inside both.

## Decision

- **Two layers** (`branding`, migration 0036, one row per owner): the
  admin's (owner `''`) applies to every page, and a reseller's lies over it,
  field by field, for the reseller and its customers. An empty field falls
  back to the admin's, then to XCP's. The custom CSS of both layers applies,
  the reseller's last.
- **Fields:**
  - product name (40 characters): the sidebar, the page title and the login
    card when there is no logo;
  - main colour (`#rrggbb`);
  - logo and favicon: PNG or JPEG, at most 256 KiB and 2048 pixels a side,
    checked by decoding. SVG is refused, because opened directly it could
    run script on the panel's origin.
  - footer (one line of plain text);
  - custom CSS (20 KB, no `@import`);
  - the login message (the admin's only).
- **The login page** is shown before anyone is known, so it uses the
  admin's branding (`GET /branding`, public). A reseller's own hostname
  cannot pick its branding there yet.
- **Colour without colour maths:** the web app's accents are Tailwind's
  blue scale, as CSS variables. The owner's stylesheet
  (`/branding/assets/<owner>/style.css`) redefines `--color-blue-50…950`
  and `--color-brand` with CSS relative colours:
  `oklch(from #e11d48 54.6% calc(c * k) h)`. Each shade keeps Tailwind's
  lightness, so white text on buttons stays readable whatever the colour,
  and takes the brand's hue and chroma.
- **Delivery fits the CSP:** the stylesheets, logo and favicon are files on
  the panel's own origin, linked by the page. Their URLs carry a version
  hash and are cached for a year. No CSP change is needed: custom CSS
  cannot load pictures or fonts from elsewhere (`img-src`/`default-src
  'self'`), so it cannot leak data out either.
- Admins and resellers edit theirs on the new Branding page; changes are
  audited. Customers cannot brand.

## Consequences

- A reseller's CSS can restyle, or hide, things on its own customers'
  pages; that is its business. It cannot reach other resellers' customers
  or the admin's pages.
- Browsers without CSS relative colours (older than about 2023) keep the
  default blue; everything else is unaffected.
- Not done: branding by hostname (a reseller's login page), dark-mode
  colours of their own, and email templates (ADM-UI-05).
