# ADR-0119: Nodes, stage 1

- Status: accepted
- Date: 2026-12-15
- Feature: multi-server (01-architecture.md §7), first stage

## Context

XCP runs on one server. The plan's multi-server design has a controller that manages many nodes, each with its own agent, and accounts placed
on nodes. It is a project of several stages. This is the first: an admin can add a node and make an account on it, and everything the panel
asks the agent to do for that account happens on the node. It is not the whole design (see "Not done"), and parts of the panel do not reach a node
yet; they say so instead of half-working.

## Decision

- **The controller dials the nodes**, not the other way round, so a compromised node holds no credential into the controller. A node's agent
  gets a second listener (`[agent.node]` in `xcp.toml`: address, certificate, key, client authority) with TLS 1.3 and a client certificate
  required. Its Unix socket and peer-credential rules are as before; the network listener has its own interceptors, which accept only a
  certificate of the panel's authority for client use named `xcp-controller`, and log the address of the caller.
- **The panel is the authority.** The first node makes an ECDSA authority and the panel's client certificate (kept sealed with the master
  key). Adding a node issues its server certificate for the host the panel dials and returns a bundle (authority, certificate, key) **once**; the panel
  keeps no copy of the node's key. A lost or changed bundle is made again (a new key; the old certificate stays good until it expires, one year). The panel
  checks the node's name and the authority; the node checks the panel's name and the authority. A node of another authority, another name, an
  expired certificate or no certificate is refused (tests for each).
- **Router.** The panel's agent client is a `grpc.ClientConnInterface` that picks a connection for each call, so no call site changed. The request
  is read with protobuf reflection: a `username` field names the account, and the account's `node_id` (cached for five seconds) gives the node. Every RPC
  of the agent is classified: by username, by named account fields (the rename calls), or "about this server" (the web server's, mail server's, DNS,
  firewall and MariaDB's own settings; 83 calls). A test fails on a call that is none of these, so a new call cannot be forgotten.
  **It fails closed**: an account that is unknown, a node that is down or a call nobody classified is an error, never this server (which would make
  the user, home and pool here for an account that lives elsewhere). A job that knows the node (a termination, a rename) sets it in the context.
  With no nodes at all the router sends everything to this server without a look, as before.
- **Placement.** An admin picks the node when making an account (`node_id`; it must exist and have answered at its last look, checked every minute and
  on demand; a node running another version than the panel is refused). The account keeps it until an admin moves it (ADR-0120). Its databases are on the
  node's own MariaDB (an account on a node does not take the default external database server of ADR-0118). The DNS records of its websites point to the
  node's public address; the zones stay on this server. A node cannot be removed while an account is on it.
- **A node is installed with `xcp-install --node --node-bundle FILE`**: the agent, Apache and PHP, MariaDB, Pure-FTPd, the bundle's files in
  `/etc/xcp/node` (the key 0600) and the `[agent.node]` section. It has no panel, no admin, no DNS and no mail; the panel's units are not started there.
  Running it again keeps the bundle, and a new bundle restarts the agent.
- **What does not work for an account on a node, and says so (409 `node_unsupported`)**: the file manager and everything that opens the home through
  this server's per-account helper (Web Disk, WebDAV), the terminal, email (mailboxes, calendars and contacts, mailing lists: mail is delivered here, to
  this server's disks), certificates (the answers to the CA's challenge are written here; AutoSSL skips these accounts) and phpMyAdmin. Statistics
  and bandwidth (read from this server's logs) are empty for them. Renaming and domain conversion work only where the call stays on one node.
- **Backups of a node's account are made on the node** (the agent that holds the home); the panel asks through the router and downloads through it.

## Not done (later stages)

DNS, mail and database roles on nodes of their own; (moving an account between nodes: ADR-0120); the file manager and the terminal through the node; certificates for
node domains; a firewall, PHP and web settings pushed to nodes ("config cluster"); usage and statistics from nodes; outbound-only nodes behind NAT; renewing certificates
automatically; a panel database other than SQLite.

## Consequences

The first stage was tried with two containers on Docker's bridge network (`test/e2e/install/nodes.sh`): the controller and one node. It was not tried
on separate hosts, behind NAT or through a firewall, and the node's clock, certificates and addresses are the admin's to keep right.
