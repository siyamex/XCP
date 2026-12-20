# ADR-0163: Calendars and contacts of mailboxes on a node

- Status: accepted
- Date: 2026-12-20
- Feature: USR-MAIL-13 for accounts on a node (a "not done" item of ADR-0160)

## Context

Calendars and contacts (ADR-0111) are Radicale behind the panel: a client signs in at `/cal/<address>/`, the panel checks the mailbox's password and
passes the request to the local Radicale with a secret only the two know. Since ADR-0160 a node runs its own mail server, Radicale included, but the
panel refused mailboxes of accounts on a node, and the node's Radicale listens on the node's 127.0.0.1 only.

## Decision

- **The tunnel of ADR-0148 gets a second target**: `target: "calendar"` with the signed-in `mailbox`. The node's agent passes the request to its own
  Radicale (`127.0.0.1:5232`), as the mailbox, with the secret it reads from its own `/etc/radicale/xcp-secret`: no secret crosses between the panel and
  the node, and the customer's password, cookies and sign-in header are never carried.
- **What may go through**: the CalDAV/CardDAV methods Radicale serves, a path that is `/` or the mailbox's own (nothing that climbs or hides a slash or a
  backslash in an escape), and only the DAV request headers (Content-Type, Depth, If-Match, If-None-Match, Destination, Overwrite, Prefer, Brief); bodies
  go with every method that has one; Radicale's ETag, DAV, Location, Allow and the like come back. The agent checks this itself, whatever the panel sent.
- **The panel** signs the mailbox in exactly as before (password, rate limits, the address in the path is the one that signs in, the feature, the methods,
  demo accounts read only), then sends the request through the node's agent instead of to the local Radicale. The calendar overview no longer refuses
  an account on a node; the addresses clients use stay the panel's.

## Not done

Calendars are not moved when an account moves between servers (the mailbox's mail goes with the home; Radicale's collections are in
`/var/lib/radicale` on the server that had them). (Mailing lists of accounts on a node: since ADR-0164.)

## Verification

Unit tests: the panel passes a node mailbox's request through the agent with the calendar target and nothing of the customer's sign-in, this server's
Radicale is not asked; the real agent over a real gRPC stream reaches a stand-in Radicale as the mailbox with the node's secret, carries only the DAV
headers and the body, and refuses another mailbox's path; the path check refuses climbing and encoded separators. `nodes.py` now makes a CalDAV request
through the panel to the node (when the package has the feature): pending its run.
