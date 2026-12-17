# ADR-0155: PrivateBin

- Status: accepted
- Date: 2026-12-17
- Feature: USR-APP-01, after ADR-0154

PrivateBin 2.1.1 (an encrypted paste bin: the browser encrypts, the server stores what it cannot read; no database, no accounts) is added as a recipe:
the project's GitHub tag archive, SHA-256 computed from the download (checked by `test/devtools/recipecheck`). The recipe writes one file, `cfg/conf.php`,
in the app's own format (the `;<?php http_response_code(403); /*` guard first, so the web server never serves it as text), with the name shown on the
page; everything else is the app's defaults. The one input is validated by a pattern that keeps quotes and newlines out of the file. No password is
involved, so none is on a command line.

Verified: unit tests, `recipecheck` (download and checksum). The VM run of `appcatalog.py` for it is **started but not reported here**; until it has
passed, the STATUS row says "doing". Not verified: pastes made in a browser, other PHP versions, a node.

`run.sh` now hands `XCP_E2E_APPS` (a comma list) to `appcatalog.py`, so one recipe can be tried without the rest.
