# ADR-0076: Environment variables per domain

- Status: accepted
- Date: 2026-12-07
- Feature: USR-ADV-05 (environment variables for web apps per domain)

## Context

Apps keep database passwords and API keys in the environment, so they need not
be written into files that end up in backups, repositories and screenshots.
XCP's Apache does not read `.htaccess`, so a customer had no place to set them.

## Decision

- **A list of name and value pairs per domain**, stored with the domain's other
  web settings, but with **its own form and route** (`PUT /domains/{id}/env`,
  which replaces the list), like the maintenance page: saving the general web
  settings keeps them, so a form that does not show the values cannot erase
  them.
- **Rendered as Apache `SetEnv`** in the domain's virtual host. With
  PHP-FPM through `proxy_fcgi` they arrive as FastCGI parameters, so PHP reads
  them in `$_SERVER` and `getenv()`. They are the same for every script of the
  domain and are not set for processes started from SSH or cron: those have
  their own environment.
- **Names**: letters, digits and underscores, not starting with a digit, at
  most 64; case kept. Names that belong to the server or change how programs
  load are refused by prefix: `LD_`, `PATH`, `HOME`, `USER`, `SHELL`, `IFS`,
  `PHP*`, `HTTP*` (the "httpoxy" family), `REMOTE_`, `SERVER_`, `REQUEST_`,
  `DOCUMENT_`, `SCRIPT_`, `QUERY_`, `CONTENT_`, `GATEWAY_`, `REDIRECT_`, `SSL_`,
  `APACHE_`, `XCP_`, `PYTHON*`, `NODE_OPTIONS`, `LANG`, `LC_`, `TZ` and a few
  others. A name twice is an error. At most 50 variables.
- **Values**: at most 1024 bytes, one line (no control characters, so none can
  start a new directive), and no `${`, which Apache would replace with a
  variable of the server's own environment when it reads its files. Quotes and
  backslashes are escaped when rendered, so a value arrives exactly as typed.
- **Secrets.** The values are stored with the domain's settings in the panel's
  database, as the web settings are, and the owner and sub-users with the
  websites area can read them back; the page hides them until asked. They are
  never written to the audit log (only the names), and they are in the
  virtual host file, which only root and the web server can read.
- Same area as the other web settings: websites, the `domains` feature, and
  not for an alias (it follows the domain it shows).

## Consequences

- A change reloads Apache for the account, like any web setting.
- Node and Python apps (ADR-0059, reverse-proxied) get their own variables from
  their own settings; these are for what Apache runs.
- Not done: a separate "secret" kind that cannot be read back, per-folder
  variables, and variables for cron jobs.
