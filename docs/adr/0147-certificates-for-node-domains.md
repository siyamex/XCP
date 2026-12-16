# ADR-0147: AutoSSL for the domains of an account on a node

- Status: accepted
- Date: 2026-12-16
- Feature: multi-server (01-architecture.md §7), a "not done" item of ADR-0119

## Decision

AutoSSL used to skip accounts on nodes (the HTTP-01 answers are written to a folder on the controller, and the node serves the domain) and the SSL pages refused them.
Now:

- the agent has two calls, `ACMEChallengePut` (token and body, written as `/var/www/xcp-acme/<token>`, mode 0644, token of 16 to 128 `[A-Za-z0-9_-]`, body up to
  4096 bytes, through `os.Root` so nothing leaves the folder) and `ACMEChallengeRemove` (a token that is gone is not an error). They carry a `username`, so the router
  sends them to the account's node (and the job also names the node in the context);
- for an account on a node, the AutoSSL job checks that the domain **points to the node's public address** (not this server's), issues with the node in the
  context, and the ACME issuer publishes and removes the answer through the node's agent instead of the local folder. A node with no public address is skipped
  with a note;
- the certificate is stored as for any account and goes to the node with the site's configuration, as before;
- the "not on a node" refusal of the SSL pages is gone.

Wildcards (DNS-01) need nothing on the node: the answer goes into the zone hosted here.

## Not done

- Tested with a fake CA and a fake agent (a domain on a node is issued with the node named, a domain pointing to the controller is skipped, the agent call refuses bad
  tokens and writes where it should). **Not tried against a real CA or a real node**, and not in `nodes.sh`; the node's own Apache must already serve
  `/.well-known/acme-challenge/` from that folder, as xcp-install sets it up.
- The node must be reachable by the CA on port 80 at its public address; nothing checks that beforehand.
- Certificate files on the node are pushed with the site apply, as in stage 1; renewing after a move of the account to another node is not special-cased.
