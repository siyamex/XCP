# ADR-0106: Support tickets

- Status: accepted
- Date: 2026-12-13
- Features: ADM-SUP-01 (messages and tickets between users, resellers and admin), RSL-SUP-01 (an inbox from
  their customers, with escalation to the admin), USR-SUP-01 (contact support; the per-page help links are not part of this)

## Context

Customers of a reseller, resellers and the admin need a place to talk inside the panel instead of by
scattered email, with the right person answering: a customer's reseller, and the admin for what the
reseller cannot do.

## Decision

- **Who writes to whom.** A customer's ticket goes to the reseller that owns its account, or to the admin
  when the account is the admin's own. A reseller's ticket goes to the admin. The admin does not open
  tickets (it answers). The party that answers is the ticket's *handler*.
- **Who sees what.** The opener sees its tickets (a customer all of its account's, through any of its
  logins); the handler sees the ones handed to it; the admin sees the ones it handles and, on request
  (`scope=all`), every ticket, and may answer any. Nobody else: another customer, another reseller or a
  sub-user (the whole area is closed to sub-users) gets "not found".
- **Conversation.** A ticket is `open` (waits for the handler), `answered` (waits for the opener) or
  `closed`. The opener's message opens it again, even from closed; the handler's marks it answered. Either side
  may close. Messages are plain text up to 8000 characters, a ticket has at most 200 messages and a login at most ten
  open tickets.
- **Notes.** The handling side may leave a note that the opener never sees (not in the thread, not by mail,
  and not counted in what the opener's view says). A reseller's escalation reason is a note.
- **Escalation.** The reseller handling a customer's ticket can hand it to the admin: the ticket becomes the
  admin's, open, and leaves the reseller's inbox. The customer keeps its ticket and sees that the admin has it.
  The admin's own tickets and a reseller's own tickets cannot be escalated.
- **Mail.** The opener is mailed when the handling side answers: a customer through the notice `ticket_reply`
  (text editable like the other notices, switched off with them), a reseller at its login address. The
  handler is mailed when the opener writes or a ticket is handed over: a reseller at its login address, the admin
  at the server's admin address. Mail goes out in the background; a failure is logged and never fails the request.
  The audit log records the action (create, reply, close, escalate) and never the text.
- **Removal.** The tickets of a removed account are removed with it.

## Consequences

- A ticket handed to the admin leaves the reseller's list; it cannot follow the answer there. The customer sees
  the admin's reply in the same ticket.
- A customer account moved to another owner keeps its tickets with the old handler until they are closed.
- No attachments, no internal assignment between several admin or staff logins, no email-in (replying by
  email), and no per-page help links; those can follow.
