# ADR-0243: The CSV mail import can change existing addresses

- Status: accepted
- Date: 2026-12-29
- Feature: USR-MAIL-15 (updating, left out by ADR-0072)

## Decision

- The import takes `update` (off by default, so a file still cannot change anything by accident). With it, a row
  of an address that exists changes it:
  - **A mailbox** gets the password and quota given, and keeps what is left empty. No password is made for it.
    What the file has no column for (sign-in, receive and send switches) stays.
  - **A forwarder** is replaced by the row's targets or reject message.
- The other rules of ADR-0072 stay: all rows or none, a dry run first, and an address twice in one file is a
  mistake. Existing addresses do not count against the package's limits. The limit of 100 now counts password
  hashes: new mailboxes, and existing ones that get a password.
- The change is made on the mailbox as it is inside the transaction, so a switch turned off while the passwords
  were being hashed is not turned back on. If an address was removed meanwhile, nothing is imported.
- The answer counts `updated` apart from what is made, and marks each such row, so the check shows what an
  import would overwrite. The audit entry has the count.

## Consequences

- An import never removes an address that is missing from the file.
