# ADR-0045: Dashboard announcements follow ownership and are dismissed per login

- Status: accepted
- Date: 2026-11-18
- Feature: ADM-UI-03 (news and announcements on user dashboards)

## Context

Admins mail customers (ADM-ACC-16, broadcast), but a maintenance window or
news belongs on the dashboard too, for as long as it matters. Resellers
have customers of their own and must not reach anyone else's.

## Decision

- **Writers and audiences** (`announcements`, migration 0035): the admin's
  (owner `''`) go to customers (every customer on the server, resellers'
  included), resellers, or all. A reseller's go only to its own customers
  (accounts it owns).
- **Readers** see announcements that have started and not ended, from the
  writers above them, warnings first, at most 20. Admins write them and see
  none on their own dashboard.
- **Content:** a title (200 characters, one line), plain text (4000
  characters, shown with its line breaks, never as HTML), a level (info or
  warning), a start (default now) and an optional end.
- **Dismissing** is per login (`announcement_dismissals`): it hides the
  announcement for that reader only, and the writer sees how many hid it.
  It is a `/me/` action, so someone helping a customer through "login as"
  cannot dismiss for them. Dismissals are not in account backups.
- Only the writer changes or removes an announcement, and those changes are
  audited. At most 100 per writer.
- Resellers get the Messages page in their menu, where the announcements
  live next to the welcome message and notices.

## Consequences

- Announcements reach readers only when they open the panel; important ones
  should also be mailed (broadcast).
- Not done: links or formatting in the text, per-package audiences, and
  announcements on the login page.
