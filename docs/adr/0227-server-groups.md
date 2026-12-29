# ADR-0227: Server groups and placement by capacity

- Status: accepted
- Date: 2026-12-29
- Feature: M6 server groups, M6 server capacity (P1)

## Context

Nodes (ADR-0119) let an admin put an account on another server. Accounts were placed only when an admin picked
the node by hand. An order from the store always landed on this server, and a node had no limit.

## Decision

- A node has a **group** (lowercase letters, digits and dashes) and a **most accounts** limit (0 means no limit).
- A package names a **server group** in its limits (`server_group`). Only an admin can set it.
- An account made without a chosen node, on a package with a group, goes to the online node of that group with
  the fewest accounts that is below its limit. Ties go by name. This covers store orders as well.
- If no node of the group has room, account creation fails with `409 no_capacity`. The account is not put on
  this server instead, because the admin chose the group for a reason.
- An admin who picks a full node, for a new account or a move, gets `409 node_full`.
- A package without a group keeps the old behaviour: this server, or the node the admin picked.

## Consequences

- This server is never in a group. A host who wants it in the pool adds no group to the package.
  `shortcut: this server cannot join a group; add a setting for it if hosts ask.`
- Load is measured by account count, not disk or CPU.
- Migration 0136 adds `group_name` and `max_accounts` to `nodes`.
