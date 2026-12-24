# ADR-0193: Installer: Matomo

- Status: accepted
- Date: 2026-12-24
- Feature: TODO-whmcs-parity B2

## Context

Matomo (web analytics) was left out as a web-only installer (ADR-0187). It has no command line installer, and its web installer
keeps its state in a session across redirects, so its pages cannot be run one by one as MyBB's are (ADR-0192). Each page is a thin
call into Matomo's own classes, though.

## Decision

- Recipe `matomo`, version 6.0.1, from builds.matomo.org, pinned by the SHA-256 of the https download (the same file as the GitHub
  release asset).
- A `write` step puts a script, `.xcp-install.php`, in the install folder. It does what the installer's steps do, with the same
  classes: the config file with the database and the site's host as trusted, the tables, the plugins, the superuser, the first
  website, and the `.htaccess` files that close Matomo's folders. Then it marks the install complete.
- It runs twice: `config` writes the config file, `install` does the rest and removes the script. Matomo's plugins remember table
  names from when they load, so the second run has to start with the database already in the config.
- The passwords, the superuser's login and email, and the first website's name and address come from standard input. The script
  holds none of them.
- A cron job (ADR-0187) runs `php console core:archive` at five past every hour, so reports are ready when someone opens them.
  Matomo still builds them in the browser when needed, as it does by default.
- No updates and no copies yet.

## Consequences

- The script uses Matomo's internal classes, not a public interface. A new version of the recipe must be tried on a server before
  it is pinned, as for every app.
- Matomo shows the tracking code for the first website under Administration, Websites; the installer's tracking-code page is skipped.
