# ADR-0072: Bulk import of mailboxes and forwarders from CSV

- Status: accepted
- Date: 2026-12-07
- Feature: USR-MAIL-15 (bulk import of mailboxes and forwarders from CSV)

## Context

A customer who moves a company's mail, or sets up a school, has dozens of
addresses. Making them one at a time is slow and a mistake in the middle
leaves half of them made.

## Decision

- **A CSV text** with a header line. The columns are `address` (or
  `email`); `type` (`mailbox` or `forwarder`; by default a forwarder when it
  has `to` or `reject`, else a mailbox); for mailboxes `password` and
  `quota_mb`; for forwarders `to` (addresses separated by semicolons) or
  `reject` (a message). Commas, semicolons or tabs may separate the columns,
  as a spreadsheet saves them in some countries; a byte-order mark, quotes,
  Windows line ends and empty lines are fine. A column of another name is an
  error that names the columns, so a typo cannot silently lose a password.
- **Every row is checked with the rules of the single forms**: the domain is
  one of the account's that can have mail (not a wildcard or an alias), the
  name, the password rules, the quota against the package, the package's limit
  of mailboxes and forwarders, the address not made yet, a reject forwarder
  not on a mailbox's address (and the other way round), the length of a
  message. Rows are also checked against each other.
- **All or nothing.** If any row has a mistake nothing is made, and the answer
  says which line and why, so the text can be corrected as a whole. A dry run
  does the same checks and changes nothing. Applying is one transaction with
  one apply job, one DKIM key per domain that needs one, and one audit entry
  with the counts and never a password. If another change takes an address
  between the check and the transaction, the unique constraint stops it and
  nothing is made.
- **A mailbox without a password gets one**: 24 random characters of the kinds
  the server's rules ask for, made on the server and shown once, in the answer
  to the import that made it, never stored in the clear and never in the audit
  log or the dry run. The answer is not cached. The page offers them as a
  download.
- **Limits.** 128 KB, 200 rows, 100 mailboxes: each mailbox password is an
  Argon2id hash of 64 MB, which is done four at a time after the checks, so
  the checks stay fast and the transaction does not wait for the hashes.
- **Who.** The email area of a sub-user, like the single forms. Another
  account's owner gets nothing.

## Consequences

- A change made to the account while the import runs is not a problem: the
  worst case is that the import stops with "was made meanwhile" and nothing
  is made.
- The made passwords are in the browser until the page is left; a customer who
  loses them sets new ones as for any mailbox.
- Updating existing mailboxes and forwarders from a file: ADR-0243.
- Not done: importing the password hashes of another server (the importers of ADR-0062
  do that), catch-all and autoresponders.
