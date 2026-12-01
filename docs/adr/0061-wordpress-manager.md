# ADR-0061: WordPress manager on WP-CLI

- Status: accepted
- Date: 2026-12-01
- Feature: USR-APP-02 (WordPress manager)

## Context

Most sites on shared hosting are WordPress. Customers expect one page
that finds their WordPress sites, however they were installed, and does
the common work: updates, maintenance mode, debugging, a lost admin
password, moving to a new address, basic hardening, and automatic updates.

## Decision

- **Detection reads files and runs no code.**
  - The agent walks the home with `fsx`, so symlinks cannot lead it out.
    It goes four levels deep and skips `mail`, dot folders, `node_modules`
    and `wp-content`.
  - A site is a folder with `wp-config.php` and `wp-includes/version.php`.
  - The version is read from `$wp_version` in that file. The customer's
    PHP does not run.
- **Everything else is WP-CLI** (ADR-0056), run as the account in its
  slice through `systemd-run`, in the site's folder, with
  `--skip-plugins --skip-themes` so a broken plugin cannot break the tool.
  - Plugin and theme updates are the exception: they must load what they
    update, so they run without those flags.
  - The agent turns an action and its few checked parameters into an argv.
    Nothing the customer types becomes a program or an option of its own.
- **The actions:**

  | Action | What it does |
  | --- | --- |
  | Core, plugin and theme updates | Updates, then `core update-db`. |
  | Maintenance mode | On or off. |
  | Debug mode | `WP_DEBUG`, logging to `wp-content/debug.log`, never displayed. |
  | Admin password reset | The new password goes to standard input (`--prompt`). |
  | Search and replace | Two http(s) URLs, over all tables, skipping `guid`. |
  | Hardening | `DISALLOW_FILE_EDIT`. |
  | Automatic updates | Core (`WP_AUTO_UPDATE_CORE`: minor, true or false), and all plugins and themes. |
  | Maintenance | Verify core checksums; flush the cache. |

- **Details on request.** A site's details are read when the customer opens
  it, by a few WP-CLI calls: the address, pending updates, maintenance and
  debug state, file editing, and the core auto-update setting.
- **The panel's side.**
  - It checks that the folder is one the agent detects before acting.
  - Each action is a job, and the job's result keeps the end of the output.
  - A new password is carried in the job encrypted with the master key.

## Not done

Cloning a site to staging and pushing it back. That needs a second
database and file copies both ways, with URL rewriting. It is left for
later.

## Consequences

- Detection is as good as the layout. A site deeper than four levels, or
  one whose `wp-config.php` sits above its root, is not found.
- Actions trust WP-CLI to behave in the site's folder, as the account. A
  site the customer broke can make an action fail; it cannot make it do
  more than the account may.
