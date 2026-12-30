# ADR-0252: Mail filters for all mailboxes of an account

Status: accepted (2026-12-30)

## Decision

- An account can have up to 20 filter rules that run for each of its mailboxes, new ones included, before the mailbox's own rules. cPanel calls them global filters.
- They are put into each mailbox's script when the account's mail is applied. The mail server's setup does not change.
- They are rules only. A mailbox whose owner wrote a Sieve script keeps that script as it is and does not get them.
