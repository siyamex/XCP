# ADR-0060: App installer with reviewed recipes

- Status: accepted
- Date: 2026-12-01
- Feature: USR-APP-01 (app installer)

## Context

Customers want one-click installs of common PHP apps, starting with
WordPress. The installer must not become a way to run arbitrary downloads
or scripts. 07-security.md §10 says recipes are reviewed YAML, pinned by
version and SHA-256, with no remote scripts.

## Decision

- **Recipes are built into XCP.** They are YAML files embedded in the
  binary and reviewed like code. A test loads every one and checks it.
  Adding an app means adding a recipe in a release; there is no remote
  catalogue. The first recipe is WordPress.
- **A recipe declares:**
  - The app's version, and one archive: an `https` URL with its SHA-256.
    The folders to strip are declared too.
  - Whether it needs a MariaDB database.
  - The inputs it asks for, each with a pattern. Passwords are marked as
    such.
  - Install steps, and optional update and version steps.
- **Steps are fixed commands.** A step is an argv whose program is one of
  a few tools: `wp`, `php`, `composer`. It runs in the app's folder as the
  account, through `systemd-run` in the account's slice, like Composer and
  WP-CLI (ADR-0056). There is no shell.
  - `{{name}}` fills a value into one argument and never makes new ones.
    Each recipe argument has a fixed prefix (`--title={{title}}`), so a
    value can never become an option of its own.
  - Secrets (the database and admin passwords) go to the step's standard
    input (WP-CLI's `--prompt`), never to the command line, which other
    users can see in `ps`.
- **Download and unpack.** The agent downloads the archive as root into
  `/var/cache/xcp/recipes/`, named by its SHA-256, and checks the hash. A
  file that does not match is deleted and the install fails. The archive
  is then unpacked by `tar` running as the account, into the app's folder,
  so it can write nothing the customer could not.
- **The folder** is the domain's document root or a folder below it. It
  must be empty: XCP's own placeholder page does not count, and is removed.
- **The panel's side.**
  - The database and its user are made through the databases service, so
    the package's limits apply. The password is generated.
  - Inputs are checked against the recipe's patterns.
  - The install job carries its filled-in steps encrypted with the master
    key, because they hold passwords.
  - Installs are listed with their recipe, version, folder, database and
    state.
- **Update** runs the recipe's update steps (WordPress: `wp core update`
  and `update-db`) and reads the version again.
- **Uninstall:**
  - The app's folder is emptied by `find -delete`, running as the account,
    but only when the install wrote into it. An install the agent refused
    (a folder that was not empty, a bad download) leaves the folder's own
    files alone.
  - Its database and user are deleted through the databases service.
  - The panel asks first: removing an app at the domain's root empties
    the document root.

## Consequences

- The catalogue grows only with XCP releases. That is slower than a remote
  catalogue, but nothing is installed that was not reviewed.
- An app installed into a folder shares it with nothing else. Files the
  customer adds there later go with an uninstall.
- Recipes cannot use a web-based installer; they need a command-line
  install, as WordPress has through WP-CLI.
