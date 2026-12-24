# ADR-0189: A package can install an app on new accounts

- Status: accepted
- Date: 2026-12-24
- Feature: TODO-whmcs-parity B3

## Context

Hosts sell "WordPress hosting": an account that already has WordPress on it. In XCP the customer had to open the installer
after the account was made.

## Decision

- A package has a new option, `limits.auto_app`: the id of an app from the installer, or empty.
- When an account on that package becomes active (made from the panel, the API or an order), the installer puts the app on the
  account's primary domain, in `public_html`, as the account's own install.
- Only apps whose recipe says `auto_install: true` may be picked. Such a recipe must need no answer from a person: each of its
  inputs has a default, is a password (a random one is made) or is an email (the account's, or `admin@<primary domain>`).
  WordPress is the first such app. Saving a package with another app is refused (`limits.auto_app`).
- If the install fails, the account is still made; the panel logs a warning and the customer can install the app themselves.

## Consequences

- The app's admin password is random and not shown anywhere. The customer signs in by asking the app for a password reset to
  the account's email, or removes and reinstalls the app from the installer.
- Changing an account's package later does not install or remove anything.
