# ADR-0160: Mail for accounts on a node, stage 1

- Status: accepted
- Date: 2026-12-20
- Feature: multi-server, the mail role of a node (a "not done" item of ADR-0119)

## Context

An account on a node had no email: the panel refused it ("not available for an account on a node yet"), the node was installed without a mail
server, and the account's mail name pointed at the controller. The data the agent needs is already per account (`MailAccountApply` names the
account, so the router sends it to the node), but three things were tied to the controller: the sending limits (xcp-mailpolicy reads the panel
database), the mail settings (pushed only to this server) and the DNS (the mail name stayed here; the routing check compared MX targets with
this server's address only).

## Decision

- **A node runs a mail server**: `xcp-install --node` installs Postfix, Dovecot, Rspamd and Roundcube like a panel server (`--no-mail` leaves them
  out). Calendars and mailing lists stay on the controller and are still refused for an account on a node.
- **The account's mail follows the account**: the mail name (`mail.<domain>`) points to the node when the zone is made for an account on a node, and
  moves with the account between servers (ADR-0120's address move), like its websites; moving to a dedicated address of this server leaves it, since mail
  stays here then. The mail routing of a domain counts an MX as ours when it points to the node of the account.
- **Sending limits on a node without a database**: the mail request carries the account's `mail_per_hour` and whether its mail is held. The agent writes
  them, with the logins of the mailboxes that may sign in, to `/var/lib/xcp/mail-limits/<account>.json` (root:xcp 0640; the passwords stay in the root-only
  fragment). On a node (its config has `[agent.node]`), xcp-mailpolicy reads those files, again at most once a minute, instead of the database. A hold or
  its release on an account on a node sends its mail again, so the node learns it at once. The controller writes the files too and keeps reading its
  database.
- **Settings**: the mail settings job applies them to every node that answers, each with its own host name (its server greets and signs as itself);
  a node without a mail server is noted. The admin's "sync settings to nodes" also queues that job, so a node added later catches up.
- **What customers are told**: the mail page, Thunderbird's and Outlook's automatic setup and the Apple profile name the node's host name as the mail
  server; webmail opens on the node's host name (as phpMyAdmin does, ADR-0159); the deliverability check looks at the node's address and name.
  Expired webmail sign-ons are removed on the nodes too.

## Not done

- Delivery search and the bounce counting that holds an account automatically read this server's mail log: an account on a node has neither yet
  (an admin can still hold it by hand, which reaches the node).
- The mail queue page shows this server's queue only. Mail bytes of node accounts are not counted with their traffic.
- A package's new `mail_per_hour` reaches a node with the account's next mail change, not at once.
- Calendars, contacts and mailing lists for accounts on a node; a node behind NAT receiving mail (it needs a public address).
- The node's IPv6: the mail name has only the node's IPv4 address, as the websites do.

## Verification

Unit tests: the limits file (only mailboxes that may sign in, of the account's own domains; removed with the account; a server without the folder writes
nothing), xcp-mailpolicy's file decider (limits, held, unknown logins, read again after the minute), an account on a node (routing local through the node,
the node's name for mail apps, the request carries the limit, a hold reaches the node, the settings reach the node under its name), the installer
(a node installs mail), the zone tests (the mail name follows a node account; a dedicated address does not take it). End to end: see STATUS.
