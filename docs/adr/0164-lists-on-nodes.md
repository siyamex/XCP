# ADR-0164: Mailing lists of accounts on a node

- Status: accepted
- Date: 2026-12-20
- Feature: USR-MAIL-14 for accounts on a node (a "not done" item of ADR-0160 and ADR-0163)

## Context

Lists (ADR-0117) are Mailman's core, run by the panel through Mailman's REST API on `127.0.0.1:8001`. With mail on nodes (ADR-0160) the list
mail of an account on a node arrives at the node, so its lists must be in the node's Mailman, whose API listens on the node only.

## Decision

- **A node can run Mailman** like a panel server: `xcp-install --node --mailing-lists` (the installer's mail step sets it up the same way: the REST
  login in `/etc/xcp/secrets/mailman-rest`, Postfix reading Mailman's address map, the prototype archiver of ADR-0158).
- **The tunnel gets a Mailman target** (`target: "mailman"`): the node's agent passes the request to its own Mailman API with the node's own REST login,
  so the panel holds no password of a node's Mailman. Only GET, POST, PATCH and DELETE under `/3.1/` go through (no path that climbs or hides a
  separator), with only Content-Type carried and Content-Type, Content-Length and Location back.
- **The panel's list service works on the account's server**: one helper gives the Mailman client of the account's server (this one, or its node's
  through the tunnel) and a context that sends the agent's calls (the Postfix reload after a list is made or removed, the archive reading) to the same
  server. Every list action, the start-up reconcile of archive policies and the public archive work for lists on nodes. A terminated account's lists are
  removed from its node's Mailman (its node is given, since the account row is gone by then).

## Not done

Moving an account between servers does not move its lists (Mailman's lists and members stay in the old server's Mailman); a node without Mailman shows
"not installed" for its accounts' lists. Calendars are not moved either (ADR-0163).

## Verification

Unit tests: the agent signs in to a stand-in Mailman with the node's login over a real gRPC stream, carries a PATCH body and refuses paths outside the API;
the list service makes a list, a member and a change in the node's Mailman through the tunnel with no password of its own, never asks this server's
Mailman, and removes a terminated account's lists from the node. `nodes.sh` now installs the node with Mailman and `nodes.py` makes a list for the node
account and sends it a post through the node: pending its run.
