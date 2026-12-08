# ADR-0098: Incremental backups

- Status: accepted
- Date: 2026-12-08
- Feature: ADM-BAK-03 (incremental backups)

## Context

Every backup was a complete archive of the home, the mail and the databases, so a
daily schedule of a large account wrote the whole account every day. The
plan names a deduplicating snapshot engine (restic or kopia); that needs a binary
on every server, a repository per destination and a second restore path.

## Decision

- **Incremental archives in the same format family**, made by the same code: the
  files of the home that changed after a time (`tar --newer`, which looks at the
  change time too, so a renamed or re-moded file is included), `homelist.txt` (every
  path the home has, NUL separated, from `find`, so deletions are known),
  `incremental.json` (the parent file and the time), `account.json`, the databases
  **in full**, and the manifest. Hard links are stored as the files they are, so no
  entry points at one the archive lacks. A partial backup is never incremental.
- **A chain**: a complete backup, then incremental ones, each on the one before. The
  panel keeps the parent (`backups.parent_id`) and the agent reads it from the archive.
  The time is two seconds before the parent was started, so everything that changed
  after the parent began reading is in the next one, whatever the parent read.
- **Put together on use, never on the way**: opening a backup (browsing it, restoring
  files, databases or a removed account, downloading it) goes through one function of
  the agent. An incremental archive is put together from its chain into a complete
  archive of the ordinary kind in `.full/` (root-only, with the account's backups; the
  newest two are kept, a deleted backup takes its own): the newest archive whole,
  then each older one gives the files of the newest list that no newer one had. Its
  manifest is made again with the checksums of what it holds, so the restore's own
  check applies unchanged. Nothing leaves `homedir/`; a loop, a parent that is another
  account's or not a backup name, or a missing link is refused with the name of the
  missing backup. Downloading an incremental backup gives that complete archive.
- **Chosen by the schedule or by hand**: the schedule (the server's, and a
  reseller's or customer's own, ADR-0093) has `incremental` and `full_every` (a
  complete backup after that many in a chain; 0 means 7, 2 to 30): the newest finished
  backup of everything of the same schedule is the parent while its chain is short
  enough. A user or admin can also ask for one (`incremental` in the request); with
  no complete backup to build on, or a full chain, that is a 409 `no_parent`.
- **Chains are kept whole**: pruning removes a backup beyond the schedule's
  `keep` only when no other backup builds on it, so the newest `keep` backups can
  always be put together; the old chain goes when the next complete one is far enough
  back. A backup that others build on cannot be deleted by hand (409
  `has_dependents`). If the parent has gone when the job runs, the backup is made
  complete and says so.
- Remote copies are the archives as they are (the smaller incremental files); a
  chain brought back from a destination must be brought back whole.

## Consequences

- The first browse, restore or download of an incremental backup reads its whole
  chain (and writes one complete archive of `.full/`), so it takes about as long as
  a complete backup's content takes to copy; later ones use the copy.
- A file's content is stored again only when it changed; the databases are stored in
  full each time, and the home's list of paths is rewritten (a few bytes per file).
- Not done: block-level deduplication between files and between accounts, encryption of the
  repository, and incremental backups of the databases.
