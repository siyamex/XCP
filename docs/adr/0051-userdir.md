# ADR-0051: ~user URLs serve static files on the server's own name only

- Status: accepted
- Date: 2026-11-29
- Feature: ADM-WEB-10 (`~user` URLs on/off)

## Context

`http://<server>/~user/` (Apache's mod_userdir) shows an account's
public_html before its domain points to the server. Turning it on as Debian
ships it would open holes that the accounts' own virtual hosts close:
- PHP runs only through each account's pool, set in its virtual host. The
  server's own host has no PHP handler, so `config.php` would be sent as
  source, with its database password.
- Debian's `userdir.conf` and `<Directory />` allow FollowSymLinks. A link in
  public_html to another account's files, which the web server's group can
  read, would serve them.
- Password-protected folders and blocked addresses are `<Directory>` rules
  inside the account's virtual host. They do not apply on another host.
- UserDir is server-wide, so every customer domain would answer `/~other/`.
- A suspended account's files would stay online.

## Decision

- **Off by default**, a server setting (`web.userdir`). Turning it on or
  off makes the agent write or remove two managed files, check Apache's
  configuration and reload it. Then every site is applied again.
  - `userdir.conf` (server level, included by `xcp.conf`) loads
    mod_userdir, sets `UserDir public_html` and `UserDir disabled`, sets
    `Options SymLinksIfOwnerMatch` for `/home/*/public_html`, and has the
    location rules.
  - `userdir-host.conf` (inside the server name's HTTPS host, after its
    "deny everything") has the location rules again, so the order holds
    there.
  - Debian's `userdir.conf` is not enabled.
- **Location rules:** `/~name/` is allowed. Under it, dot files and
  scripts or dumps (`.php*`, `.phtml`, `.pht`, `.phar`, `.inc`, `.cgi`,
  `.pl`, `.py`, `.sh`, `.sql`, `.bak`, `.log`, `.ini`, any case) are
  refused. Only static files are served.
- **Per account,** in its own vhost file:
  - `UserDir enabled <user>` only when the account is not suspended and no
    password-protected folder or address block covers public_html.
  - Every one of its virtual hosts turns UserDir off, so customer domains
    never answer `/~name/`.
  - All of these lines sit in `<IfModule mod_userdir.c>`.

## Consequences

- The preview shows static pages and assets only, not PHP.
- `.htaccess` files are not read on the server's host
  (`AllowOverride None` there), so rules that a site keeps only in
  `.htaccess` do not protect files under `/~user/`. The setting's hint says
  so through "static files only", and admins turn it on knowingly.
- Changing an account's protections or suspension applies its site again,
  which adds or removes its line.
