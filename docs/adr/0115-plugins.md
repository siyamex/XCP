# ADR-0115: Plugin manager

- Status: accepted
- Date: 2026-12-14
- Feature: ADM-DEV-03 (install, enable, disable and update plugins)

## Context

The plan (08 section 6) describes plugins with a backend executable per plugin, its own system user and a scoped token. That is a
large surface: code from a third party running on a hosting server beside every customer's data. A first plugin system
should be useful and safe by construction before it is powerful.

## Decision

- **A plugin is static web files and a manifest, with no code that runs on the server.** A `.tar.gz` bundle (5 MB; 20 MB unpacked; at most
  500 files) with `plugin.json` at its top: `id`, `name`, `version` (three numbers), `description`, `author` and one to five
  `entries` (`label`, an `.html` page of the bundle, and the roles that see it: admin, reseller, user). Unknown fields are refused.
- **The bundle is checked while it is unpacked into a new folder**: only regular files and folders (a link, a hard link or a device refuses the
  whole bundle), names without `..`, backslashes or odd characters, only web file types (html, js, css, json, text, images,
  fonts; no php, no executables, no files without an extension), no duplicates, and `xcp-sdk.js` is reserved for the panel.
  Unpacking uses `os.Root`, so nothing can land outside the folder. The folder replaces the old one only when everything has passed
  (the old version comes back if the database write fails).
- **Install and update**: a new plugin is installed switched off. A bundle with the id of an installed plugin must have a newer version (409
  `not_newer` otherwise) and keeps whether it was on. Uninstall removes the row and the files. Each step is audited, with the
  bundle's SHA-256.
- **Pages run in a frame that has no origin.** The panel shows a page in `<iframe sandbox="allow-scripts allow-forms">` (no
  `allow-same-origin`), loaded from `/plugin-ui/<token>/<file>`. The token (the plugin id, an expiry of one hour and an HMAC with a
  key made at start) is the only credential: the frame sends no cookies, and the route is outside the API's rules. The files are
  sent with `Content-Security-Policy: sandbox allow-scripts allow-forms; default-src 'self'; connect-src 'none'; form-action 'none'; frame-ancestors 'self'`,
  `X-Frame-Options: SAMEORIGIN` and `nosniff`, so a plugin's script cannot read the panel's pages, cookies or storage, call its API
  or send data anywhere. A token is made by `POST /me/plugins/{id}/open`, only for a page whose roles include the caller's, of a plugin that is on.
- **The way out of the frame is a small SDK**, `xcp-sdk.js`, which the panel serves: `window.xcp` has `theme`, `role`, `locale` and
  `toast(text)` through `postMessage`. The parent accepts messages only from that frame.
- Routes: `GET`, `POST /server/plugins`, `PUT`, `DELETE /server/plugins/{id}` (admin only); `GET /me/plugins` (the menu) and
  `POST /me/plugins/{id}/open`. Tokens (API) cannot use `/me/*`. The pages of the caller's plugins are in the menu; the admin's page is Plugins.

## Not done

Backends, scheduled tasks, event subscriptions, dashboard widgets, app recipes and an API for plugins (they need a scoped token and a process
of their own, as the plan says); signing and a catalog to update from; permissions in the manifest (there is nothing to grant: a plugin
page can show what it holds and talk to the panel's menu only).

## Consequences

A plugin cannot do much besides pages that show their own content, which is the price of being safe to install from anyone. The extension
points above can be added one at a time, each with its own permission in the manifest.
The browser behaviour of the sandbox (the frame, the messages) follows the standard and the headers are tested, but the page was not
driven in a real browser in this work.
