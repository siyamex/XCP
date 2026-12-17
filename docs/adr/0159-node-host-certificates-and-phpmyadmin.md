# ADR-0159: Certificates for the nodes' host names, and phpMyAdmin for accounts on a node

- Status: accepted
- Date: 2026-12-17
- Feature: multi-server, two "not done" items of ADR-0119 (database role of a node: phpMyAdmin)

## Context

An account on a node has its databases on the node's MariaDB (ADR-0119), but phpMyAdmin was refused for it ("not available on a node yet"):
the sign-on ticket is a file on the machine that runs phpMyAdmin, and the panel sent the browser to its own host. Every node already installs
phpMyAdmin and serves it at `https://<node host name>/phpmyadmin/` (the installer's database step runs there too), but with the node's self-signed
certificate, since AutoSSL only kept the panel's own host name certificate.

## Decision

- **AutoSSL keeps a certificate for every node's host name** (the server-wide run, after the panel's own): the host name the node reports, which must
  resolve to the node's public address; the HTTP-01 answer is published through the node's agent (ADR-0147's way), the certificate is stored per
  node (`node_host_certs`, the key sealed with the master key and bound to the node), and installed on the node with the usual host certificate call
  (`/etc/xcp/ssl/hostname.crt`, Apache reloaded, mail and FTP refreshed where they run). It is installed again on every run, so a node set up again gets
  it back; a valid one is not issued again. A node behind NAT (the CA cannot reach it), without a public address or a host name, or that does not
  answer is skipped, and the job's result says why for each node.
- **phpMyAdmin for an account on a node**: the sign-on call names the account, so the router already sends it to the node, which makes the temporary
  MariaDB user and the ticket there; the panel now sends the browser to `https://<node host name>/phpmyadmin/xcp-signon.php?ticket=...` instead of
  refusing. A node behind NAT is refused with a message that says why (a browser cannot reach it); a node that has not reported its host name yet too.
- **Expired sign-on users are dropped on every node** that answers, by the same ten-minute job.

## Not done

A node's host name must be reachable by browsers and by the CA on ports 80 and 443; nothing checks it beforehand (the job reports the CA's answer).
phpMyAdmin through the panel for nodes behind NAT (it would need the tunnel of ADR-0148 for a PHP application). Mail on nodes (ADR-0119) is still
not done, so "mail and FTP refreshed" means FTP for now.

## Verification

Unit tests: a node's host name is issued with the node in the context and installed on it, a node behind NAT is skipped, a valid certificate is not
issued again and is stored; the sign-on of an account on a node returns the node's host name, and one behind NAT is refused. **Not tried with a real
CA or a real browser on a node.**
