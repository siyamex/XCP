# ADR-0176: Installed apps: an admin link, and a backup before an update

- Status: accepted
- Date: 2026-12-22
- Feature: TODO-whmcs-parity B3

## Context

The installer's list of installs showed each app's address, version and state. It did not link to the app's admin page, and an update ran
with no backup made first.

## Decision

- A recipe may name `admin_path`, a path under the install's address (`/wp-admin/`, `/administrator/`, `/adm/`, ...). The install's view
  carries `admin_url`, and the customer's, reseller's and admin's lists show it as "Admin". Apps that are their own admin (phpMyAdmin,
  Roundcube, PrivateBin) name none.
- `POST /app-installs/{id}/update` takes an optional `{"backup": true}`. The installer then starts one of the account's own backups, of its
  files and databases, through the backup service, so the usual limit of three applies and a full set is refused with that error before
  anything is queued. The update job uses the account's lock key, so it runs after the backup job. It updates only if that backup ended
  `ok`; otherwise it fails, says why, and leaves the app as it was. In the screen, "Back up first" is ticked by default.
- No body still means an update without a backup, so the API stays compatible.

Not done: **cloning** an install to another folder or domain. Each app keeps its own address, and often its folder, in its database and
its configuration. Cloning safely needs an app-specific step in each recipe, and the WordPress manager is the place to start.

## Consequences

- Unit tests cover the admin link, an update refused when the backup failed, and an update after a backup that worked.
- Not tried on a server yet (TODO C).
