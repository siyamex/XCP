# ADR-0161: The mail log of nodes: deliveries, bounce holds and mail bytes of accounts on a node

- Status: accepted
- Date: 2026-12-20
- Feature: multi-server, three "not done" items of ADR-0160

## Context

With mail on nodes (ADR-0160), an account on a node had no "track delivery", was never held automatically when its outgoing mail kept bouncing, and its
mail bytes were not counted: all three come from Postfix's log, which xcp-logd reads from this server's journal only.

## Decision

- **The agent reads its machine's mail log**: `MailLogRead` returns Postfix's journal entries after a cursor (an empty cursor answers "now" and
  nothing, so a node's past is not counted), at most about 2 MiB a call. It runs `journalctl` with the unit fixed by the agent; the caller's cursor is
  checked (no option, no newline, bounded). The journal reading of xcp-logd and of the agent is one function (`logd.ReadJournal`).
- **The controller follows each node's log** in the job that already counts nodes' web and FTP traffic (once a minute): the lines go through the same
  parser as this server's, with one parser per node kept between rounds (a message's lines may span them), the cursor is stored with the other offsets.
  The mail bytes are added to the domains of the node's own accounts, and the deliveries that concern one of them (sender, recipient or original
  recipient) are stored with this server's.
- Because they are stored like this server's, **"track delivery" shows them and the bounce check holds such an account** (the hold then reaches the
  node, ADR-0160), with no change to either.

## Not done

The mail queue page still shows this server's queue only. The parser's state of a node is in memory: after the panel restarts, a message whose lines
spanned that moment is not counted (as with xcp-logd). Brute-force detection from a node's logs (failed mail and FTP sign-ins on the node).

## Verification

Unit tests: a node's mail log counts a message to a mailbox of its account (bytes and a delivery), not a message of an account elsewhere, and a message
over two rounds; the agent call refuses bad cursors and answers "now" the first time. Not tried against a real node's journal yet.
