# ADR-0174: The app installer for admins and resellers

- Status: accepted
- Date: 2026-12-22
- Feature: TODO-whmcs-parity B1

## Context

The app installer (ADR-0060) was reachable only from a customer's own menu (Advanced, App installer). An admin had to sign in as the
customer to install WordPress for them. A reseller could not use it at all. During review the user could not find the installer.

## Decision

- The installer's account routes (list, install, update, remove) now also accept resellers, for their own customers' accounts. Admins keep
  the accounts they own, as before; an account of a reseller's stays the reseller's.
- `GET /app-installs` lists every install in the accounts the caller manages, each with its account's id and username.
- "App installer" is in the admin's and the reseller's Accounts menu. On that page they:
  - see every installed app, with its version, any newer version, its address and its state;
  - pick an account, or click one in the list, and get that account's installer: the same catalogue, installs, updates and removal the
    customer has.
- A customer's own installer is unchanged.

## Consequences

- An admin still can't install into a reseller's customer's account from here. The reseller does that, or the admin signs in as the
  customer, as for the rest of that account's contents.
- The customer's feature list ("apps") limits only the customer. The admin and the reseller can install into an account whose package
  leaves the installer out.

## Addendum: found when a reseller tried it (TODO D5 to D7)

- A reseller got 403 from the domain list of their customer's account, so the installer's domain menu stayed empty. The domain list
  now lets a reseller read the domains of the accounts they own (others are "not found").
- A reseller got 403 from `GET /jobs/{id}`, so no progress showed for any job they started, here or elsewhere. A reseller now sees
  the jobs they started and the jobs of the accounts they own.
- The "Every installed app" table didn't show a new install until the page was reloaded. It now refreshes after an install and while
  an app is installing or being removed.
- A reseller opening a customer's account saw seven red "You do not have permission" cards (web settings, maintenance, preview, env,
  PHP, protected folders, DNS, SSL): those routes are for the admin and the customer. For a reseller the page now lists the domains
  read-only and leaves those cards out; the reseller changes them signed in as the customer, which the page offers. The page and the
  account form no longer ask for the server's nodes and database servers unless an admin is looking (TODO D12).
