# ADR-0120: Moving an account between nodes

- Status: accepted
- Date: 2026-12-15
- Feature: multi-server (01-architecture.md §7), second stage (first item)

## Context

ADR-0119 places an account on a node when it is made and says "there is no move". An admin who sets up a node later, or wants to empty one,
has to make the account again by hand. This adds the move: an admin sends an account from this server to a node, from a node back to this server,
or (in principle) from one node to another.

## Decision

- **One job per move** (`account.move`, `POST /accounts/{id}/node` with `node_id`, "" for this server; admin only; 202 with the job). It has the
  account's lock (`account:<id>`), is unique per account (a second request while one is queued or running is 409 `busy`) and is never retried:
  it either completes or puts everything back.
- **What is carried is a backup.** The panel makes a full backup of the account where it lives (the same code as a manual backup, kept with no
  record), reads it through the agent router a megabyte at a time and writes it on the other side with a new agent call, `BackupWrite` (offset must
  match, a `.part` file renamed when the last part arrives, never replacing a backup that is there, name checked as for any backup). Every call names
  its node explicitly (`store.WithNode`); the move never relies on the router's lookup of where the account is.
- **Its other backups go along**, oldest first (an incremental backup needs its parent), so the rule of ADR-0119 that an account's backup files live
  on its node still holds and download, restore and delete keep working. Remote destinations are not touched.
- **The copy is checked** (`BackupInspect` on the receiving side reads the whole archive against its manifest, and every file's size is compared)
  before anything changes.
- **The switch** is one transaction setting `accounts.node_id`; the router is told to forget the account. From then on the account is made on the
  new node by the ordinary apply (user, home, limits, websites, cron, FTP, database users), the backup's home and databases are put in, and its
  DNS zones are queued again in a second transaction (the records of its websites point to the node's public address, or to this server's again),
  which also records the audit entry `account.move`.
- **Failure leaves the account where it was.** Until the switch the old server is untouched and only partial files on the new side are removed.
  After it, any failure switches the account back, removes what was made on the new node (user, home, databases, websites and the copied
  backups) and fails the job; the account keeps working on the old node with its data. The temporary backup is removed on both sides in
  every case.
- **Cleanup of the old side comes last and does not fail the move.** The old node loses the account's websites, databases, cron and FTP, its Linux
  user and home, and its backups. The account's rows and its backup settings stay (the "backups" extra is skipped: its removal would delete them).
  If the old side cannot be cleaned (it is down, say) the job still succeeds, says so in its log and result (`cleanup_error`), and the old copy
  stays there for the admin to remove.
- **Refused up front (409 `move_unsupported`)** when going to a node, for an account that has what does not work on a node yet (ADR-0119): mailboxes,
  email forwarders, mailing lists, certificates, PostgreSQL databases, or databases on an external MariaDB server (ADR-0118; moving databases
  between servers is its own item). Also: the node it is on already (`same_node`), a node that is not online (`node_down`), an account that is
  not active or suspended, and anyone but an admin. Going back to this server has no such limits.
- The account page has a "Move to another server" card for admins when there are nodes.

## What the move does not do, and what it costs

- **Changes made after the backup was taken are lost**: the account keeps running on the old node while the copy is made and checked, and nothing
  stops its owner writing meanwhile. A big account takes long (a megabyte per round trip, twice: read and write). There is no "stop the site,
  then copy" mode yet.
- DNS answers cached under the zones' TTL still name the old address for a while.
- The website records (A, and AAAA when going to a node) are rewritten to the new address; AAAA records of its websites are removed going to a node and not made again going back; records the user pointed elsewhere stay.
- The statistics the old node kept (logs, bandwidth) are not carried.
- Node to node is the same code with the node named on both sides; it was unit-tested with two fakes but not tried, as that needs a third machine.

## Consequences

`BackupWrite` is a new agent call (a root-only write into the account's own backup folder, as importing from a destination already does). It is
classified in the router by its `username` like the other backup calls. The two-container test (`nodes.sh`) now moves an account with a file, a
database row and a backup to the node and back, and checks both sides.
