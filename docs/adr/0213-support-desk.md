# ADR-0213: The support desk

- Status: accepted
- Date: 2026-12-28
- Feature: M8 support tickets: departments, priority, files, email-to-ticket, assignment, statuses, notifications, reopening (P1);
  predefined replies, ticket reporting, search and filtering (P2)

## Context

Tickets (ADR-0106) were a plain conversation: open or closed, one inbox per answering side. A hosting desk needs to route tickets
to a team, rank them, hand one to a person, take files and take mail.

## Decision

- **Departments** belong to the side that answers: the admin's, or a reseller's. A customer picks one of its provider's when it
  opens a ticket. A department may have an email address; mail about its new tickets goes there.
- **Priority**: low, normal (default), high, urgent. The opener picks it; the answering side can change it. High and urgent
  tickets say so at the start of the mail subject.
- **Assignment**: a ticket the admin answers can be given to an admin or a staff login. That person is mailed when it is given to
  them, and gets the ticket's later mail before the department and the admin address.
- **Statuses**: `on_hold` and `in_progress` join open, answered and closed. Only the answering side sets them. The opener can
  reopen a closed ticket (`PATCH status=open`), as well as by writing to it.
- **Files**: up to three files of 2 MiB with each message, stored in the database. They are only ever served as
  `application/octet-stream` downloads with `nosniff`, so a file cannot run as a page of the panel. Names are cut down to letters,
  digits and `._()+-`. A note's files are the answering side's only.
- **Canned replies** belong to the answering side, like departments. Both are saved together with `PUT /tickets/desk`.
- **Tickets by email**: the admin makes a secret, and the mail system or a mail provider posts each mail as JSON to
  `/tickets/inbound`, signed like the bridges (ADR-0210). The sender must be the one active customer or reseller login with that
  address. A subject with `[#<ticket id>]` of a ticket the sender is on adds a reply; anything else opens a ticket. Mail from the
  desk carries `[#<id>]` in its subject, so replying to it lands on the same ticket. The message is marked "by email".
- **Search and filters**: by status, priority, department, assignee (`me`), and words in the subject, the opener's name or any
  message.
- **Report**: tickets by status, open ones by priority and department, opened per day over 30 days, and the median time to the
  first answer.
- Staff get a **tickets** area covering all of this, except making the inbound secret.

## Consequences

- Mail "From" can be forged. Tickets by email trust the address as WHMCS and others do. Anyone who wants more should leave the
  secret unset, which keeps the hook closed.
- Files sit in the SQLite database. Three files of 2 MiB per message and 200 messages per ticket bound the growth.
  shortcut: files in SQLite; move them to disk if desks keep many large files.
- Resellers have no staff, so their tickets cannot be assigned.
