# ADR-0192: Installer: MyBB

- Status: accepted
- Date: 2026-12-24
- Feature: TODO-whmcs-parity B2

## Context

MyBB was left out of the catalogue because its installer is web pages only (ADR-0187). Each page is a function of
`install/index.php`, picked by the form's `action` field, and reads the form through MyBB's own input class.

## Decision

- Recipe `mybb`, version 1.8.41, from the release zip on GitHub, pinned by the SHA-256 of the https download. The first step moves
  `Upload/` up and removes the documentation, and makes an empty `inc/config.php` with mode 0600, which the installer fills.
- The steps then run the installer's pages in order (tables, data, theme, board settings, administrator), each in a process of its
  own, with `$_POST` set to what the form would send. The board name, the administrator's login and email, and both passwords come from
  standard input, so nothing a person typed is put into PHP code or onto a command line. The board name refuses `<>"$`{}\`.
- Each page ends with a form for the next page, and that is how a step knows it worked. A failed page shows its own form again, and
  the step prints its text. The last page must leave `install/lock`; the last step then removes `install/`, as MyBB asks.
- The board's address, home page and cookie path come from where it is installed (`/fm/` for a forum in `public_html/fm`).
- No updates and no copies yet: MyBB's upgrade runs `install/upgrade.php`, which is removed.

## Consequences

- MyBB runs its scheduled tasks on page views (`task.php`), so it needs no cron job.
