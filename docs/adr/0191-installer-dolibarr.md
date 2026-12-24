# ADR-0191: Installer: Dolibarr

- Status: accepted
- Date: 2026-12-24
- Feature: TODO-whmcs-parity B2

## Context

Dolibarr (ERP and CRM) was left out of the catalogue as a web-only installer (ADR-0187). Its install pages turn out to run from the
command line too: `step1.php`, `step2.php` and `step5.php` take their answers as arguments when PHP runs them as a script.

## Decision

- Recipe `dolibarr`, version 24.0.4: GitHub's source archive of the release tag, pinned by the SHA-256 of the https download (84 MB).
  The project publishes no checksum; its release zips are on SourceForge mirrors only.
- The first step keeps the archive's `htdocs/` as the site and removes the rest of the tree (developer tools and scripts the web
  could reach). It makes `documents/`, Dolibarr's data folder, next to the code with a `.htaccess` that refuses the web.
- Steps 1, 2 and 5 of the installer each run in a process of their own, in the same in-process way as OpenCart (ADR-0184):
  passwords come from standard input and are put in the page's argument list, never on a command line. A shutdown function
  judges each page, since they exit 0 on error: steps 1 and 2 show their Next button only on success, and step 5 must leave
  `documents/install.lock`, which shuts the install and upgrade pages.
- Questions: the administrator's login and password. No email: Dolibarr asks for none.
- No updates and no copies yet: Dolibarr's upgrade runs its own migration pages, and a copy would need the paths in `conf.php`
  rewritten.

## Consequences

- The first sign-in opens Dolibarr's setup page (company, modules), as after a web install.
- Dolibarr's scheduled jobs (`scripts/cron`) are removed with the rest of the tree; the jobs module can still be run from its page.
