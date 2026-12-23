# ADR-0179: The customer's menu follows the package's features

- Status: accepted
- Date: 2026-12-22
- Feature: TODO-whmcs-parity D13

## Context

Found in the human test pass: a customer whose package left out Redis, SSH, the terminal, the malware scanner, calendars, Web Disk, PHP
extensions and the WAF still saw all of them in the menu, on the home page and in the search. Each one opened a page with "You do not have
permission for this." The server checks the package's feature list on every call; the menu didn't know that list.

## Decision

- `GET /me` gives a customer login (user or sub-user) `features`: the feature list of its account's package. Other logins don't get it.
  If it can't be read, it's left out and the menu shows everything, as before; the server still refuses what the package doesn't allow.
- The web app keeps one table from a customer tool to the feature the server checks for it (for example Terminal needs `ssh`; the installer,
  WordPress, developer tools and Node.js apps need `apps`). The sidebar, the home page and the search leave out a tool whose feature is
  missing. Tools with no entry are always shown. A test checks that every entry names a real customer tool.
- For a sub-user, the areas it was given still apply on top.

## Consequences

- Turning a feature on in a feature list shows the tool to its customers at their next page load.
- Cards inside a page that need a feature the package lacks (mailing lists, uptime, custom directives) already hide themselves when the
  server refuses them; they still ask the server first.

## Addendum (2026-12-23): cards ask only with the feature

- The cards inside customer pages that need a feature (calendar, mailing lists, WebDisk, PHP extensions, uptime, custom directives,
  the customer's own backup destinations) are not drawn and don't call the server when the package lacks the feature. Before, each
  asked and was refused with a 403 on every page load.
- `features` is now sent empty when the package allows nothing; before, an empty list was left out and read as "show everything".
