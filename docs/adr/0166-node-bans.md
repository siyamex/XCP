# ADR-0166: Brute-force bans for nodes

- Status: accepted
- Date: 2026-12-20
- Feature: ADM-SEC-01 for nodes (ADR-0119 left the firewall on this server, and nodes' failed logins were not counted)

## Context

The firewall (ADR-0017) and the brute-force protection worked on this server only: xcp-logd counted its failed SSH, mail and FTP logins, and the rules
went to its nftables. A node's SSH, mail and FTP were open to guessing. The whole firewall was deliberately not pushed to nodes (ADR-0151): its rules
name this server's ports, and a "closed" policy or a restriction could shut the panel out of a node's agent port.

## Decision

- **A node gets a firewall that only bans**: this server's active bans and deny list, the policy open, none of its ports, restrictions, rate limit,
  country blocking or SMTP rule. Every address of this server (its interfaces, and its public addresses as the DNS settings name them, for a panel behind
  NAT) is on the node's allow list, which nftables checks before any ban or deny, so the panel and the node keep reaching each other whatever is banned.
  It goes with every apply of the firewall (a ban, an unban, a change of the lists), to every node that answers; a node without nftables or that does not
  answer is noted in the job's result.
- **Nodes' failed logins count**: the agent's journal call of ADR-0161 also returns the entries of the services whose failures xcp-logd counts (ssh,
  dovecot, pure-ftpd), with their unit; the node traffic job matches them with the same patterns and hands them to the same ban logic (`logd.Brute`, also
  what xcp-logd uses). A ban is the panel's: it holds on this server and on every node, and appears in the firewall page like any other.
- The firewall being off, or the protection off, or an address on the allow list, bans nothing, as before.

## Not done

The panel's own failed sign-ins were already counted; a node has no panel. Rate limiting and country blocking stay this server's only.

## Verification

Unit tests: a node's request holds only the bans, the deny list and the allow list with this server's addresses (nothing of the ports, restrictions,
rate limit, countries or SMTP rule; a firewall that is off is off); three failed SSH logins of one address on a node ban it, one failure of another does
not. Not end to end yet.
