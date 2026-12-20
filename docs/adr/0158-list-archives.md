# ADR-0158: Mailing list archives

- Status: accepted
- Date: 2026-12-17
- Feature: USR-MAIL-14 (mailing lists), after ADR-0117

## Context

ADR-0117 left out web archives: Mailman's archive web app, HyperKitty, is a Django application with its own database, search index and web
server setup. Customers still want a list's past posts readable, by the owner and often by anyone.

## Decision

- **Mailman's own prototype archiver keeps the posts**: `[archiver.prototype] enable: yes` in `mailman.cfg` (set by `xcp-install`). It stores
  every post of an archived list as a file of a maildir, `/var/lib/mailman3/archives/prototype/<name@domain>/{new,cur}`. No HyperKitty, no
  extra service, no search.
- **The agent reads it** (`ListArchiveIndex`, `ListArchiveMessage`, controller-only like the lists): newest first, From, Subject and Date with MIME words
  decoded, and the first text/plain part of a post (quoted-printable, base64, UTF-8 and Latin-1 decoded; at most 256 KiB, then marked cut). HTML-only
  posts show no text. Mailman's user owns the tree and the agent is root, so paths are resolved inside `/var/lib/mailman3` with `openat2` and no
  symlink is ever followed (fsx), the list address and the message key are checked against patterns, and a message file must belong to the same
  user as its maildir, so a hard link to another user's file is not read.
- **A setting per list, kept by the panel**: never (the default), private (the account reads its archive in the panel) or public (anyone reads it
  at `/archives/<address>`). Mailman's own default is public for every list, so the panel's record (`mailing_lists.archive`) is the truth and
  Mailman's `archive_policy` follows it: set when a list is made, when it is viewed or changed, and for every list once when the panel starts. A
  list made before this change therefore archives nothing until its owner chooses.
- **The account reads its archive whatever the setting**: posts kept while it was on stay readable after it is turned off.
- **The public archive** (`GET /api/v1/archives/{address}[/{key}]`, no sign-in, and the page `/archives/<address>`) answers only for a public list of
  an active account (on this server or a node, ADR-0164); anything else is a 404, so the page says nothing about other lists. Senders show as their name, or a
  masked address (`m…@example.com`), and every address in subjects and texts is masked the same way, so a public archive is not a list of addresses
  to send spam to. 120 reads per client address in ten minutes.

## Not done

Search, threads (posts are a flat list by date), attachments (only the text is shown), HTML posts, deleting single posts from the archive,
removing a deleted list's archive files (the panel does not; whether Mailman does was not checked, so they may stay on the server, readable by
root only), an archive for lists on nodes (lists are not on nodes yet), a mbox download, and a public index of all public lists.

## Verification

Unit tests: the agent's reader against a real maildir (plain, multipart with quoted-printable, encoded words, base64 Latin-1, a cut long post,
paging, bad names and keys; on Linux also a symlinked message and a symlinked folder, which are not read), and the service (a new list archives
nothing, the owner reads, another customer cannot, public with masking, private and a suspended account's list are not public, the startup
reconcile turns Mailman's public default off). End to end (`lists.py`, real Mailman in a container): see STATUS.
