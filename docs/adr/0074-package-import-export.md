# ADR-0074: Import and export of packages as JSON

- Status: accepted
- Date: 2026-12-07
- Feature: ADM-PKG-04 (import and export packages)

## Context

A second server, a test server, or a rebuilt one needs the same plans. Making
twenty packages by hand in forms is slow, and a copy through the database would
carry ids that mean nothing elsewhere.

## Decision

- **A document of names.** `{format: "xcp-packages", version: 1, feature_lists:
  [{name, features}], packages: [{name, feature_list, limits}]}`. A package names
  its feature list; there are no ids, no owners and no dates, so the file moves
  between servers and can be kept in version control. Unknown fields are refused,
  so a typo in a limit cannot silently become "unlimited".
- **Export** (`GET /packages/export`): an admin gets every feature list and
  every package; a reseller gets their packages and the lists those use.
- **Import** (`POST /packages/import`, query `dry_run`, `overwrite`): every
  entry is checked with the rules of the forms (names, limits, known features,
  the list a package names being in the document or on the server, names
  twice). If any entry has a mistake nothing is made and each row says what and
  why. Otherwise all entries are made in one transaction with one audit entry
  that has the counts.
- **Matching is by name.** The same name with the same settings is
  `unchanged` (so importing a file twice is harmless). The same name with other
  settings is an error unless `overwrite` is on, then it is replaced in place,
  keeping its id, so accounts that use it keep it and get the new limits as for
  an edit. Nothing is ever deleted by an import.
- **Who.** Admins and resellers can import packages; only an admin can make or
  change feature lists (a reseller's document may name the admin's lists, and a
  list in it must match one on the server). A reseller's packages stay theirs.

## Consequences

- An overwrite changes limits for existing accounts of that package, as an edit
  does; the dry run lists which packages would be replaced.
- Packages that exist only on the server are left alone, so an import is also a
  way to add a few packages to a server.
- Not done: exporting accounts (the backup and transfer tools do that), and
  importing feature lists for resellers (RSL-PKG-02).
