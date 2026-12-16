# ADR-0126: Recipes an admin adds without a rebuild

- Status: accepted
- Date: 2026-12-16
- Feature: USR-APP-01, after ADR-0125

## Context

A request for "all possible apps, like a marketplace". Hundreds of apps are not something one release can honestly deliver: each recipe needs a
pinned vendor download, an install that runs unattended, and a real install on a server before it is trusted (ADR-0125). What can be delivered is
the way to grow the catalogue without a new XCP release.

## Decision

- `xcp-api` also reads `/etc/xcp/recipes.d/<id>.yaml` at start (`appinstall.DropInDir`). The files are the same format as the built-in recipes and
  go through the same checks (https `.tar.gz` with a SHA-256, tool allow-list, step rules, one file per id).
- **A bad file never stops the panel**: it is skipped and logged (`recipe skipped`). So is a recipe whose id is already in the catalogue; a drop-in
  cannot replace a built-in one.
- Recipes still run as the account with the same limits, so a drop-in is no more powerful than a built-in. Only root can write the folder.
- **Not done**: a remote marketplace index fetched by the panel. It would let a third party put steps on every server; that is a supply-chain
  decision, not something to add quietly. Also not done: zip and tar.bz2 archives (Drupal's and Nextcloud's alternatives, Matomo and others);
  that is the next engine change.

## Consequences

- A new app is a YAML file in a folder plus an `xcp-api` restart; `appcatalog.py` shows whether it works.
- The folder must be readable by the `xcp` user (the unit is `ProtectSystem=strict`, so reading `/etc` works).
- Tested: `TestDropInRecipes` (good file added; taken id, unknown field and wrong file name skipped; missing folder adds nothing). Not run on a VM.
