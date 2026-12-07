# ADR-0083: Links in the menu

- Status: accepted
- Date: 2026-12-07
- Features: ADM-UI-04 (custom links and menu items), RSL-UI-01 (support links, part of a reseller's own branding)

## Context

A hosting company has a billing system, a help desk and a status page, and its
customers should reach them from the panel they log in to. Resellers want their
own, not the host's.

## Decision

- **Links belong to the branding** (ADR-0046): each owner (the admin, a
  reseller) has a list of at most eight `{label, url}` pairs, saved with the
  other branding settings. A save that leaves `links` out keeps them; an empty
  list removes them.
- **What the pages show**: the reseller's links if the customer's reseller has
  any, otherwise the admin's, like the other branding values; the login page
  shows the admin's. A reseller sees their own (or the admin's) in their menu.
  They are shown under "Links" at the bottom of the menu and open in a new tab
  with `rel="noopener noreferrer"`.
- **Only addresses that cannot run script**: `https://` and `http://` with a
  host and no embedded credentials, or `mailto:` with an address. `javascript:`,
  `data:`, `ftp:`, relative paths and addresses with whitespace are refused, as
  are labels that are empty, longer than 40 characters or on more than one line,
  and addresses over 300 characters.
- **Not a new menu item inside XCP's own groups**: the links sit apart from the
  panel's own tools, so a link cannot pretend to be one. A page of the panel
  embedded in a frame is not offered.

## Consequences

- A reseller's links replace the admin's wholesale; there is no merging, so a
  reseller who wants the host's billing link adds it again.
- Links are the same for every role of that owner's customers; per-role or
  per-package links are not done.
