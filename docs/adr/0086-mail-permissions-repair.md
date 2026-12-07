# ADR-0086: Repair of mailbox permissions

- Status: accepted
- Date: 2026-12-07
- Feature: ADM-MAIL-10 (repair mailbox permissions; mailbox format conversion)

## Context

Dovecot writes each mailbox as the account's user (every virtual user has the
account's UID) with mode 0700 for folders and 0600 for files. Mail put there by
a restore run as root, a copy by the file manager of an admin, or an import from
another server arrives owned by root or with open modes, and Dovecot then logs
"permission denied" and the customer sees a mailbox that will not open or
mail that does not arrive.

## Decision

- **An agent operation, `MailRepairPermissions(username, uid)`** that walks the
  account's `mail` folder and gives each folder and file the account as owner
  and group and 0700 or 0600 as mode, changing only what differs and counting
  what it looked at, fixed and skipped.
- **It cannot be tricked into touching anything else.** The agent runs as root
  and the mail folder is the account's to write in, so the walk is done inside a
  directory file descriptor of the account's home (`fsx`): every step opens
  its entry without following links, links and special files are left alone and
  counted as skipped, and the account cannot swap `mail` or a folder for a link
  while it is walked. A bigger tree than five million entries is not walked to the
  end.
- **A job, for one account or for all**: `POST /server/mail/repair-permissions`
  with an account or an empty `account_id`; admins only; the job's result has the
  numbers of accounts, entries checked, fixed and skipped, and accounts that
  failed; it is audited. Accounts being created or removed are skipped.
- **Format conversion is not done.** XCP keeps every mailbox as Maildir under
  the account's home; there is a single format, so converting to mdbox would
  mean a second storage layout to configure, back up, restore and quota. If it
  is ever wanted it is `doveadm` with `dsync` per mailbox, not a permission
  repair.

## Consequences

- Repairing every account on a large server reads every mail file's metadata
  once; it takes minutes, not seconds, and is a job for that reason.
- It does not repair Dovecot's indexes: if they are damaged Dovecot rebuilds
  them when the mailbox is opened again.
