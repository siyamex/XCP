# ADR-0054: Custom Apache directives instead of template overrides

- Status: accepted
- Date: 2026-11-30
- Feature: ADM-WEB-03 (template overrides and include editor)

## Context

Admins sometimes need Apache directives that XCP has no setting for:
- a header
- a `<Location>` rule
- a proxy to an app
- a module option

Other panels offer this in two ways:
- **Replacing the vhost template.** The admin's copy then goes stale with
  every XCP upgrade, and it can drop security rules: the home folder
  denial, `SymLinksIfOwnerMatch`, the PHP-FPM socket.
- **Include files the admin edits.**

## Decision

Includes only, at three levels, all admin-only:

- **Global.** `/etc/apache2/xcp/include.conf`, which every served virtual
  host includes with `IncludeOptional`. The agent writes it, runs
  `apachectl -t`, and reloads Apache. It puts the old file back if Apache
  refuses the new one. The text is stored as a setting.
- **Account and domain.** These are stored in their own tables, which
  cascade with the account or domain and move with the account. They are
  rendered inline into the account's vhosts. A domain's text also applies
  to its aliases.
- **Order.** The includes come last in a vhost, after redirects: global,
  then account, then domain. Later lines can override XCP's settings and
  the earlier includes.
- **Where they do not apply.** Suspended sites and the HTTP→HTTPS redirect
  vhost leave them out.
- **Tried before saved.** The panel builds the account's site request with
  the new text and applies it right away. If Apache refuses it, the API
  answers 409 `check_failed` with Apache's message and nothing is saved.
  When Apache accepts it, the text is saved and a site job applies it
  again from the database. Without this step, a bad include would be
  saved and would make every later change to the account fail: renewals,
  domains, PHP.
- **Limits.** At most 16 KiB of UTF-8 text with no control characters and
  no `<VirtualHost>` tags, so the text cannot close its host and open
  another.

## Consequences

- Admins are trusted with root-level Apache configuration, as they already
  are elsewhere (the root terminal, PHP settings).
- Text added to a suspended account is not checked until the account is
  unsuspended. The unsuspend job fails with Apache's message if Apache
  refuses it then.
- There is no full template override. If one is ever needed, it should be
  a separate, versioned feature.
