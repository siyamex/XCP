# ADR-0188: Installed apps and the rest of the panel

- Status: accepted
- Date: 2026-12-23
- Feature: TODO-whmcs-parity B3

## Context

The installer grew on its own. The other parts of the panel did not know about the apps it puts in an account:
- searching for "wordpress" found nothing;
- a domain with an app on it could be deleted or turned into an account of its own, leaving the app's record, database and cron job
  (ADR-0187) behind with no address;
- an app installed before its domain had a certificate kept showing an `http://` address;
- the security advisor said nothing about apps with updates waiting.

## Decision

- **Search**: a customer's search also finds their installed apps, by app (`opencart`) or address, kind `app`, opening the Installer page.
- **Domains**: deleting a domain, or converting an addon domain into an account, is refused (409 `has_apps`) while an app is installed
  on it or on one of the domains converted with it. This is the same rule as for subdomains: remove those first.
- **Certificates**: the installed-apps lists show an `http://` install on a domain that now has a certificate at its `https://` address,
  admin link included. The stored address does not change: it is the one in the app's own settings, which a copy (ADR-0180) replaces.
- **Security advisor**: a new check, `apps_outdated`, warns when working installs on the server are older than the installer's version of
  an app that it can update. Versions are compared number by number; an app that updated itself past the recipe does not count. It links
  to the Installer page.

## Consequences

- A customer who wants to keep an app's files while deleting its domain removes the app from the installer first. The files go with it,
  so they copy them elsewhere before.
- Apps whose own settings say `http://` still make their links with it until the owner changes them (WordPress: Settings, General).
