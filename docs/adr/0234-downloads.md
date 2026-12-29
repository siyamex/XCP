# ADR-0234: Downloads for customers

- Status: accepted
- Date: 2026-12-29
- Feature: M9 downloads (P2)

## Context

A host had no place to give customers files: setup guides, installers, or the software behind a licence sold as
a product (ADR-0230). They sent them by email or hosted them elsewhere.

## Decision

- A store keeps up to 100 files (`downloads`, migration 0141) of up to 25 MiB each. Each has a title, a
  description, a cleaned file name, and who may fetch it:
  - every customer of the store;
  - only customers on one package (`package_id`);
  - only customers with an active add-on (`addon_id`). Add-ons belong to the admins' store only.
- The file is kept in the database, like ticket attachments. Staff upload it as the raw request body, with the
  description in the query (`POST /billing/downloads`), and remove it with `DELETE`. Changing a file means
  uploading it again.
- Customers see their files on the plan page (`GET /me/billing/downloads`) and fetch one with
  `GET /me/billing/downloads/{id}`. The same rule decides both the list and the fetch, so a link to another
  customer's file answers 404.

## Consequences

- 100 files of 25 MiB is at most 2.5 GB in the database per store, which is backed up with it.
  `shortcut: files in SQLite; move them to disk when stores ask for larger files.`
- No public (signed-out) downloads and no folders.
