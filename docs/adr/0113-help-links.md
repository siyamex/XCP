# ADR-0113: Help links for the pages

- Status: accepted
- Date: 2026-12-14
- Feature: USR-SUP-01 (help links per page; contact support is ADR-0106)

## Context

A customer who is lost on a page wants a link to the explanation of that page. The panel does not ship its own manual, and
a hosting company usually has its own help pages (or a knowledge base) in its own words.

## Decision

- **One setting, the help address** (`help_url` in the branding, migration 0084): an https:// or http:// address without `?` or `#`,
  kept without a final slash, up to 300 characters. Empty means no help links. The admin sets one for everyone; a reseller may set one for their
  customers, and it replaces the admin's, like the menu links (ADR-0083). A save that leaves it out leaves it as it was.
- **The link of a page is the address plus the page's name**: on `/files` it is `<help_url>/files`, on `/accounts/xyz/...` pages the first
  path segments joined with `-`, on the home page `<help_url>/index`. A "Help for this page" link in the menu opens it in a new tab.
  The host company decides where the names lead; the panel does not check that a page exists there.
- **Nothing is sent to that site** but the visitor's browser opening it on a click.
- The address is validated as the menu links are (no `javascript:` or `data:` addresses, no credentials in it).

## Not done

A manual shipped with the panel, and help text inside the pages.
