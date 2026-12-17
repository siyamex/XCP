# ADR-0117: Mailing lists with Mailman 3

- Status: accepted
- Date: 2026-12-14
- Feature: USR-MAIL-14 (mailing lists), ADM-MAIL-13 (mailing list software on/off)

## Context

Customers ask for lists (news@example.com sent to everyone subscribed). Mailman 3 is the standard answer. Its full stack, with the Postorius and
HyperKitty web apps, is Django applications with their own database and web server setup; its core, the REST API and the mail
runners, is a single service.

## Decision

- **Mailman's core only** (`mailman3` from the distribution, no recommends): the lists, the members and the delivery. No Postorius or
  HyperKitty: the panel is the interface, and there are no web archives. Mailman keeps its own SQLite database.
- **On or off at install time** (ADM-MAIL-13): `xcp-install --mailing-lists` installs it; a server that has it keeps it on later runs
  without the flag. It is not installed otherwise, and the feature then shows "not installed".
- **The panel is the only client of the REST API** (`127.0.0.1:8001`, basic sign-in). The installer sets the API's user and a
  random password in `mailman.cfg` (root:list 0640, the other settings of the file kept) and in `/etc/xcp/secrets/mailman-rest` (root:xcp 0640)
  for the panel. The password starts with `xcp_` because Mailman takes a bare 64-digit hex string for a hash and never matches it.
- **Postfix hands list mail to Mailman through its map**: Mailman keeps `/var/lib/mailman3/data/postfix_lmtp` (list address, LMTP at
  `127.0.0.1:8024`). When that file exists, `main.cf` names it as an extra `transport_maps` and `virtual_mailbox_maps` table, so the addresses are
  accepted as recipients and delivered by Mailman, while mailboxes, forwarders and the rest are as before. Postfix joins the `list` group to
  read it, and the panel asks Postfix to reload after a list is made or removed so a new address works at once.
- **Ownership is the panel's record** (`mailing_lists`): a list is `name@domain` on a real (not alias, not wildcard) domain of the account.
  Create, change, delete and the members are the account's, through `/accounts/{id}/lists...`, behind the `mailing_lists` feature, in the "email" area for
  sub-users. The name is lowercase letters, digits, dots, dashes and underscores; names Mailman uses for a list's own addresses (`-owner`,
  `-request`, `-bounces`, ...) and a mailbox's or forwarder's address are refused; 20 lists per account. Mailman's domain is made with
  the first list and removed with the last.
- **What a customer sets**: description; who may subscribe (open, confirm by email, moderate, confirm then moderate); who may write
  (subscribers only, anyone, or every message held for the owners), which become Mailman's `default_nonmember_action` and
  `default_member_action`. The owner is subscribed as the list's owner; subscribers are added by the owner without asking them to
  confirm and removed the same way. Everything is audited.
- **A terminated account's lists are removed** from Mailman after the account (the records do not depend on the account row for that reason).
  A Mailman that is down does not stop a termination.

## Not done

Web archives (since added by ADR-0158, without HyperKitty) and a web interface for subscribers, digests and per-list texts, bounce handling settings beyond Mailman's defaults, list
moderation queues in the panel (held messages are handled by email to the owners), DKIM-aware From rewriting (DMARC "munge"), a switch to turn Mailman off again (the
package stays installed; the installer never removes it), reseller-owned accounts (the same rule as Web Disk: a reseller's customers manage their own).

## Consequences

Lists work with real mail: the end-to-end test sends over SMTP to a list address and reads the delivery in a subscriber's mailbox, and checks
that a stranger's post is not distributed. Adding the file to `main.cf` means a server without Mailman is rendered exactly as before.
