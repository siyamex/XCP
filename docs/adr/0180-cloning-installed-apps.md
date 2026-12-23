# ADR-0180: Cloning an installed app

- Status: accepted
- Date: 2026-12-23
- Feature: TODO-whmcs-parity B3

## Context

Customers want a copy of a site to try changes on (a staging copy) or to start a second site from. ADR-0176 left cloning out: an app keeps
its address, and often its folder, in its database and its configuration, so a plain file copy points back at the original. Two sites on one
database would also overwrite each other.

## Decision

- An installed app can be copied to an empty folder of a domain of the same account (`POST /app-installs/{id}/clone`, a "Copy" button in
  the list of installed apps). The folder is checked like an install's: not inside or around another app, and empty but for XCP's
  placeholder page.
- The job copies the files (the agent's tree copy, now also within one home when neither folder is inside the other, into an empty
  folder), then the database into a new database and user (a new agent call, `DatabaseCopy`: `mariadb-dump` of one of the account's
  databases loaded into another, as a temporary user that may use only the target). Then the recipe's `clone` steps run in the copy.
- A recipe says `cloneable: true`. One with a database must have clone steps; the recipe check refuses it otherwise.
  - WordPress: `wp config set` for the database name and user, PHP for the password (read from standard input, never on a command line;
    `wp config set` cannot read a positional value from it), then `wp search-replace` from the old address to the new one, `guid` left as is.
  - DokuWiki and PrivateBin: no database and no stored address, so the copy of the files is a working copy.
  - The other recipes are not cloneable yet: each needs its own steps, tried on a real install.
- The original is never changed. A failed copy is listed as failed with why; uninstalling it removes what it wrote.

## Found on the way

- WP-CLI's `--prompt` prints the command back with the value it read, so install job results held the database and admin passwords, and the
  WordPress manager's password reset held the new password. Both now blank whatever a step got on standard input out of the output kept.
  Results of jobs run before this change still hold them.
- systemd-run, which runs recipe steps, reads an argument that starts with `$` as a variable and drops it. Recipes may no longer have one.
- The tree copy gave the target folder the source folder's mode and the account's own group. A document root the panel made is owned with
  the web server's group (0750), so the web server could no longer read a copy put there. A target folder that exists keeps its owner and
  mode now; this also applies when a domain becomes an account of its own (ADR-0096), whose new document root had the same problem.
- Removing a copy while its job waits in the queue drops its database first; the job then fails on the load, and now says so instead of
  reporting the dump's broken pipe.

## Consequences

- Copies count against the account's disk and database limits like any other files and databases.
- A WordPress site that keeps its own object cache in a shared Redis without a key prefix would share it with its copy; XCP's per-account
  Redis is the account's own, so this only matters when two copies use it.
