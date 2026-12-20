# ADR-0165: Moving an account with its mail, calendars, lists and certificates; calendars in account backups

- Status: accepted
- Date: 2026-12-20
- Feature: multi-server account moves (ADR-0120), after mail, calendars and lists on nodes (ADR-0160, ADR-0163, ADR-0164)

## Context

A move to a node refused an account with mailboxes, forwarders, lists or certificates (ADR-0120: they did not work on a node then). Mail now does,
and so do certificates of node domains (ADR-0147). Two things did not travel: calendars and address books (Radicale's folder, outside the home) and
lists (in the server's Mailman). Account backups did not carry calendars either, so a restore lost them.

## Decision

- **Account backups carry the mailboxes' calendars and address books** as `calendars/<address>/...` (in every backup that includes mail, incremental ones
  too; the panel names the mailboxes; the agent reads only regular files of those folders, never through a symlink, at most 64 MiB a file). Restoring an
  account's home puts them back for the mailboxes named: each mailbox's folder is replaced by the backup's (one the backup has none of keeps its own),
  written by root as Radicale's user, through `fsx`, at most 1 GiB in all.
- **A move is a backup and a restore**, so calendars go with the account; mail is in the home (`/home/<user>/mail`) and the account's mail is applied
  on the new server by its apply; the mail name and the websites' records follow (ADR-0160).
- **Lists move too**: before the switch, each list is made in the new server's Mailman with its settings (description, who may subscribe and post, the
  archive setting), its owners and its subscribers (up to 100 000); a failure removes what was made and leaves the account where it was. After the move,
  the lists and their Mailman domains are removed from the server it left. Their archives stay there.
- **The move's refusals** keep only what still does not work on a node: PostgreSQL databases (and, as before, databases on an external server).

## Not done

List archives are not carried over; members' delivery settings beyond their name, and held messages, are not either. A move between two nodes
goes through the panel's agent calls only (as before).

## Verification

Unit tests: calendars into a backup (only the mailboxes named, no symlink on Linux, no other mailbox) and back into another folder (the mailbox's folder
replaced, another mailbox's untouched, ownership given); lists made on the node with their settings, owners and subscribers, removed from this server
by finish, and undone on the new side; the move refuses a PostgreSQL account and no longer a list. Not end to end: the node test's controller has no
mail server, so a move with mail is not tried there.
