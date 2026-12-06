# ADR-0069: Sub-users with areas of the panel

- Status: accepted
- Date: 2026-12-06
- Feature: USR-DASH-07 (sub-users / team members: limited logins with chosen permissions)

## Context

A customer wants a colleague, a developer or a client to manage part of an
account, say only the mailboxes, without giving them the account's own
password and everything behind it.

## Decision

- **A sub-user is a login of role `subuser`** with the account's id and a
  list of areas (`logins.permissions`). It signs in like any login, with
  its own password, two-factor sign-in, sessions and API tokens. Its name
  is the account's name, a dot and a name of its own (`shop.anna`).
  Accounts cannot have a dot in their name, so a sub-user can never take
  the name of an account that is made later.
- **The areas** are email, DNS, websites, databases, statistics, malware
  scans, files, FTP, backups, cron, apps and tools, and SSH and terminal.
- **The router decides, and refuses by default.** Every route has an
  area, by the longest matching prefix of its pattern
  (`httpapi/subuser.go`). A sub-user may use a route only if its area is
  one it was given, or the route is one every sub-user has (its own
  sign-in pages, tokens, announcements, and the jobs it started). A route
  with no area is closed to it. One function checks this for a session and
  for an API token alike, so a sub-user's token is limited exactly as its
  session is.
- **A test walks the route table.** Every route a customer can reach must
  be in an area or be closed to sub-users on purpose (the team itself, the
  search over the whole account). A new route that is neither fails the
  build, so it is never granted or refused by accident. Another test
  checks that no admin or reseller route can be reached, whatever areas a
  sub-user has.
- **The services see a customer.** After the router has said yes, the
  handler gets a copy of the login with the role of a customer of the
  account, still marked as a sub-user. The stored login is never changed,
  and nothing writes a whole login back, so a sub-user cannot become the
  owner. The services need no knowledge of sub-users: the account checks
  they already make apply. A sub-user sees only the jobs it started.
- **The owner manages the team**, on the Team page: add (a first password
  that must be changed at the first sign-in), change areas (effective with
  the next request, in the same session), set a new password (which ends
  its sessions), reset its two-factor sign-in, switch it off, remove it.
  Admins can do the same for support. A sub-user cannot manage the team
  (no area gives it), nor can it give itself more. At most 20 per account.
- **Suspension.** A sub-user may sign in only while the account's own login
  is active. Suspending the account therefore shuts its sub-users out
  without touching them, and unsuspending does not wake up one the owner
  had switched off. Terminating the account deletes them, with their
  sessions, tokens and passkeys.
- **Backups.** The sub-users are part of the account's backup and come
  back with it, with their passwords and areas. A restore stops, as it
  does for any login, if one of their names is in use on the server.

## What the areas do not protect

The areas limit the panel's pages. Several of them also let a person run
code as the account or read all its data:

- Files (upload a script, request it), FTP, apps and tools, cron, SSH and
  the terminal: they run programs as the account.
- Backups: an archive holds every file, mailbox and database.

Anyone given one of those can reach what the other areas hold. The Team
page marks them "reaches everything" and says so when one is chosen.

The other areas have limits of their own that a person should know when
giving them:

- DNS can change where the account's mail goes (the MX records).
- Email can forward copies of every message to an outside address.
- Websites can publish any folder of the account except the private ones
  (mail, keys, logs, backups and hidden folders cannot be a document root).

An open terminal is checked again every minute, with the login as it is
then: taking the SSH area away closes it within a minute.

## Consequences

- Dashboard figures, global search and the account's settings are not
  available to a sub-user; its home page is the tiles of its areas.
- Not done: a log of what a sub-user did apart from the audit log (every
  action is in it, under the sub-user's own login); restricting to single
  domains or mailboxes; invitations by email.
