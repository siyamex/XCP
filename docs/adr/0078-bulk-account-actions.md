# ADR-0078: Bulk actions on accounts

- Status: accepted
- Date: 2026-12-07
- Feature: RSL-ACC-07 (bulk actions: change package, suspend, unsuspend, message)

## Context

A reseller with two hundred customers who stops paying for a month, or who
moves them all to a new plan, cannot do it one account at a time. Admins could
already move many accounts to a reseller (ADM-ACC-08), but nothing else.

## Decision

- **One call, one action, up to 100 accounts**: `POST /accounts/bulk` with
  `suspend` (and a reason), `unsuspend` or `change_package` (and a package).
  Termination, password resets and impersonation are deliberately not bulk
  actions: they are destructive or need the person's own care.
- **Each account is changed on its own**, by the same service call as a single
  change: the same scope (another reseller's customer is "no such account"), the
  same status rules, the same quota check for a package, the same audit entry
  and the same apply job. A failure of one does not stop the others, and the
  answer has a row for each in the order asked (duplicates are done once), with
  the job to wait for and, when it failed, a message that is safe to show:
  only validation and conflict messages, never an internal error.
- **Privileges**: the call needs the privilege of the single change (suspend,
  or modify) and is refused as a whole without it, so a limited reseller does
  not get a hundred "not allowed" rows.
- **Change package** keeps each account's email and PHP version, and an account
  that already has the package is reported ok without a job. The package must be
  one of the caller's, checked once before any account is touched.
- **Message** (`POST /accounts/message`) sends an email, with the variables of
  the welcome message, to chosen accounts of the caller's (an admin: any),
  through the same job as the message to all customers. Accounts that are not the
  caller's or have no email address are skipped and counted. It has no waiting
  time between messages as the list is short and chosen; the message to *all*
  customers keeps its ten minutes.
- **Page**: the accounts list gets checkboxes for resellers as well as admins,
  and a bar for the picked accounts with the action, its input and a
  confirmation for the three that change things.

## Consequences

- A hundred suspensions are a hundred jobs, each locked on its account, so they
  run one after the other per account and in parallel across accounts as the
  worker allows.
- There is no undo: unsuspending is its own bulk action.
- Not done: bulk on all accounts matching a filter (the page works on the
  checked rows; ticking "all" picks what the list shows), and a schedule for a
  bulk action.
