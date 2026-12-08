# ADR-0090: A system file editor for allow-listed overrides

- Status: accepted
- Date: 2026-12-07
- Feature: ADM-SRV-11 (system file editor for allow-listed config overrides, with validation and rollback)

## Context

XCP writes its own configuration for Apache, PHP, SSH, MariaDB and the mail
servers, and the admin may use the global include for Apache (ADM-WEB-03) and
the tuning form for MariaDB. For everything else the admin had to open a root
shell, edit a file, run the service's checker by hand and hope. A typo in
`sshd_config` is the classic way to lose a server.

## Decision

- **A fixed list of files, never a path**: the admin names a target (`sshd`,
  `dovecot`, `php-8.3`, one per installed PHP version) and the agent knows the
  one file in that service's drop-in folder that belongs to it:
  `/etc/ssh/sshd_config.d/99-xcp-custom.conf`, `/etc/dovecot/xcp/99-xcp-custom.conf` (included last by XCP's `dovecot.conf`),
  `/etc/php/<v>/fpm/conf.d/99-xcp-custom.ini`. Each folder is one the service
  already reads in full, so nothing else needs editing to make a file count. No
  other file can be named, so this is not a general file editor (the file
  manager and the root terminal are for that).
- **Validate, then reload, and put the old file back if either fails**: the file
  is written atomically, the service's own checker is run on the whole
  configuration (`sshd -t`, `doveconf -n`, `php-fpm<v> -t`), and only then is the
  service reloaded. If the checker fails, or the reload does, the previous file
  (or no file) is restored, the service reloaded again, and the answer is a
  409 with the checker's own message. Empty text removes the file. Saving the
  same text again does nothing.
- **Plain text of at most 32 KiB**, UTF-8, no control characters other than tabs
  and line breaks; the file starts with a comment that says it is managed by
  XCP, which is not shown back in the editor.
- **XCP's own settings come first for SSH**: XCP writes its login rules to
  `00-xcp.conf`, and sshd keeps the first value it reads, so an override cannot
  undo the password and root login settings of the SSH page. Other settings are
  free. A syntactically valid SSH setting can still lock the admin out (a
  different port, no password logins); the checker cannot see that, and the page
  says so.
- **Admin only.** Staff logins (ADR-0089) do not reach it. The audit log has the
  target and the size, never the text.
- Not done on purpose: MariaDB (it is restarted, and has the tuning form),
  Postfix and Rspamd (their settings are not a drop-in directory; XCP manages
  them with typed settings), and Apache (the global include already is this).

## Consequences

- `doveconf` joins the agent's allow-list of programs it may run.
- A PHP override applies to every pool of that version, as every `conf.d` file
  does; per-account PHP settings still override it where they are set.
- Overrides survive XCP's own upgrades: nothing XCP writes touches these files.
