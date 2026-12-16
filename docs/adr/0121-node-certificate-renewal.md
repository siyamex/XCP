# ADR-0121: Renewing the certificates of nodes

- Status: accepted
- Date: 2026-12-16
- Feature: multi-server (01-architecture.md §7), second stage

## Context

ADR-0119 gives each node a server certificate and the panel a client certificate, both from the panel's own authority and valid for a year.
Nothing renewed them: after a year every node would refuse the panel, or the panel would refuse the node.

## Decision

- A daily job (`nodes.renew`, 03:17) replaces what ends within 30 days.
- **The panel's client certificate** is made again from the authority and stored (key sealed). The panel's connections are made again with it
  (they are keyed on it); a node accepts any client certificate of the authority named `xcp-controller`, so nodes need nothing.
- **A node's server certificate** is made again for the host the panel dials and pushed to the node over the existing connection with a new agent call,
  `NodeCertInstall`. The panel knows when a node's certificate ends from the handshake of its once-a-minute look (kept in memory; after a
  restart of the panel it is known again within a minute). The node checks the pair, that the authority signed it for server use and that it has not
  ended, then writes the key and the certificate; a wrong push cannot lock the panel out. The listener loads the files again when they change, so the
  agent is not restarted. A node that cannot be reached is tried again the next day; the old certificate works until it ends.
- The call is in the router's local-only table (it has no account) and the panel sends it straight to the node's connection. An agent that is not a
  node (no `[agent.node]` section) refuses it.
- Audit entries `node.client_cert.renew` and `node.cert.renew`.

## Not done

The authority itself (valid ten years) is not renewed; a node's certificate for a changed address is still the admin's to reissue (ADR-0119). There is
no button or API to renew now. A renewal was tested with a real TLS listener and a shortened lead time, not over a year and not on a separate host.
