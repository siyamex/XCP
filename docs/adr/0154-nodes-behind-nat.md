# ADR-0154: Nodes behind NAT dial the panel

- Status: accepted
- Date: 2026-12-17
- Feature: multi-server (01-architecture.md §7), the last "not done" item of ADR-0119 that is about how a node is reached

## Decision

A node that cannot be reached from outside (behind NAT, a firewall it does not control) can be made **outbound**: it dials the panel, and the panel's gRPC client uses that connection.

- **Adding one**: tick "Behind NAT" on the Nodes page (or `outbound: true`). The address is then the **panel's** address as the node reaches it (port 2445 unless given), kept in the node's row, and
  fixed when the node is made. The bundle holds a **client certificate named `xcp-node-<id>`** (not a server one) and `connect` instead of `listen`; `xcp-install --node --node-bundle` writes
  `connect = "..."` in `[agent.node]` and the agent dials instead of listening.
- **The panel** listens when `[api] node_listen = ":2445"` is set in xcp.toml (off by default; open the port to the nodes only). The TLS is TLS 1.3 with a **server certificate from the panel's own
  authority** (name `xcp-controller`, made in memory and renewed when under a week is left) and a **required client certificate** from the same authority. A connection is kept only if the
  certificate is for client use, is named `xcp-node-<id>`, and that node exists and is outbound; anything else is closed.
- **Roles on the connection are the other way round**: the node serves the agent's gRPC on the connection it made (insecure transport on top of the TLS it already checked: the node verified
  the panel's certificate against the authority and the name when it dialled), and the panel's gRPC client takes that connection through a custom dialer. The panel pings it every 30 s to notice a dead one
  (the node's server allows that); when it breaks the node dials again (1 s, doubling to 30 s) and the panel's client picks the new connection up by itself, with no action by the admin. Streams (the file
  manager, terminal tunnels) work as on any node, and everything else — routing, health checks, certificates renewal, settings push, traffic counting — is the same code, because it only sees a gRPC connection.

## Not done

- One connection per node: a call while the node is reconnecting waits up to 20 seconds, then fails. No multiplexing of several connections.
- Certificates of an outbound node are renewed like the others (ADR-0121) only as far as the renewal can reach it over the connection; the daily job was not run on one.
- A node moved from forward to outbound (or back) is a new node: the flag cannot be changed.
- Tested with real TLS and real gRPC in one process (a node dials, the panel's calls work, the node restarts and the panel's calls work again; a forward node's certificate, a deleted node's and another
  authority's are refused). **Not tried across a real NAT or with the installed services**, and not in `nodes.sh`.
