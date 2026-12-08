# ADR-0096: Converting an addon domain into an account

- Status: accepted
- Date: 2026-12-08
- Feature: ADM-ACC-17 (convert an addon domain into its own account)

## Context

A customer's addon domain sometimes outgrows the account: it is sold, or it
should have its own package, login and limits. The only way was to make a new
account and move the files, mailboxes and DNS by hand.

## Decision

- **An admin or a reseller converts an addon domain of an account they own**
  (`POST /domains/{id}/convert`, with the new username, package, password and
  optionally an address). The domain must be an addon of an active or suspended
  account; the primary domain, subdomains and aliases cannot be converted by
  themselves. A reseller's conversion makes a customer of that reseller; an admin
  cannot convert a reseller's customer's domain.
- **The data moves by the domain's ID**, in one database transaction with the
  new account: the domain becomes the new account's primary domain
  (`public_html`), the subdomains and aliases under it come along, and so do its DNS
  zone, mailboxes, forwarders, redirects, web settings and certificates. A
  subdomain whose folder was inside the domain's keeps that place under
  `public_html`; one with a folder elsewhere keeps its path.
- **The files are copied, not moved.** Jobs run in order under the old account's
  lock: the old account is applied (its websites and mail let go of the domain; the
  mail server refuses a domain that two accounts have), the new account is applied
  (user, home, websites, mail), then the agent copies the domain's folders and the
  mailboxes' folders (`mail/<domain>`) into the new home. The copy is by file
  descriptors in both homes and never follows a link: folders and plain files are
  copied, links and special files are skipped and counted, files get the new
  account as owner and their modes, a file of the same name in the new home is
  replaced and the starter files that are not replaced stay.
- **Nothing is taken from what belongs to something else**: the conversion is
  refused (409 `shared_folder`) when the domain's folder is also, or holds, another
  domain's folder of the old account (an addon pointing at `public_html`, or at a
  folder that has another domain's inside). A hidden folder or `mail` cannot be the
  domain's folder.
- **The originals stay in the old account** unless the request says
  `remove_originals`, in which case the copied folders are deleted from it after
  the copy succeeded (links removed as links). Staying is the default because
  the files are the customer's.
- **What stays with the old account**: databases, FTP accounts, cron jobs, git
  and app deployments, SSH keys, backups. A DDNS host in the zone also stays. The
  page says so.
- The same pre- and post-hooks as for a new account run (`account.create`, with
  `converted_from`), and the audit log has `account.convert`.

## Consequences

- Mail for the domain is delivered to the new account's folders from the moment
  the new account is applied; messages that arrive before the copy finishes are
  merged with the old ones by name.
- If the new account cannot be set up the copy does not run (the job fails and
  says so); the database already has the domain under the new account, which the
  admin can finish by retrying the account's apply or terminate (the originals are
  still in the old home).
- Not done: moving databases with the domain, moving instead of copying (same
  filesystem rename), and converting a subdomain or an alias.
