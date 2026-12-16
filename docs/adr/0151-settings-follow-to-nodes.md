# ADR-0151: Server settings follow to the nodes ("config cluster", stage 1)

- Status: accepted
- Date: 2026-12-16
- Feature: multi-server (01-architecture.md §7), a "not done" item of ADR-0119

## Decision

The web server (Apache) settings, the TLS profile and the per-version PHP settings an admin sets on the controller are now also **pushed to every online node**:

- by themselves, after each successful change of one of those settings (a node that fails is logged, and does not undo or fail the change);
- by hand, `POST /server/nodes/sync-config` and the button "Push the settings now" on the Nodes page, which reports each node (what was pushed, or why it failed). What is pushed is read from the
  controller at that moment, so a node that was away catches up with the next push.
- the calls are the ones the controller makes on itself, sent with the node named in the context (the router follows it even for server-wide calls). A PHP version the node does not
  have is skipped with a note.

## Not pushed, on purpose

- **The firewall**: its rules name this server's ports (the panel, SSH, mail) and a node must keep its agent port open to the panel; pushing the controller's rules could shut the panel out of a node.
  A node's firewall stays its own.
- The host name, time zone and servers, resolvers, MariaDB settings, the global include and log rotation: they describe a machine, not the fleet. Account-level settings (pools, vhosts, certificates) already
  reach a node with the account.
- A node that is offline when a setting changes is not queued: it catches up at the next push (by hand or after the next change).

## Tested

A recording agent shows which node each call went to: a PHP and a TLS change reach the controller and the online nodes, not an offline one; a hand push with one failing node and one without the PHP
version reports each without stopping the others; non-admins are refused. Not tried against real nodes.
