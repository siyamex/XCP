-- The support desk (ADR-0213): departments, priority, assignment to one staff member, more statuses, files, canned replies, and
-- tickets that arrive by email.
-- A department belongs to the side that answers: owner_id '' is the admin's, else a reseller's. Mail for its new tickets goes to
-- its address when it has one.
CREATE TABLE ticket_departments (
    id         TEXT PRIMARY KEY,
    owner_id   TEXT NOT NULL DEFAULT '',
    name       TEXT NOT NULL,
    email      TEXT NOT NULL DEFAULT '',
    position   INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE INDEX ticket_departments_owner ON ticket_departments(owner_id, position);

ALTER TABLE tickets ADD COLUMN department_id TEXT NOT NULL DEFAULT '';
ALTER TABLE tickets ADD COLUMN priority TEXT NOT NULL DEFAULT 'normal' CHECK (priority IN ('low', 'normal', 'high', 'urgent'));
ALTER TABLE tickets ADD COLUMN assignee_id TEXT NOT NULL DEFAULT '';
CREATE INDEX tickets_assignee ON tickets(assignee_id, status);

ALTER TABLE ticket_messages ADD COLUMN via TEXT NOT NULL DEFAULT 'panel';

-- Files sent with a message. They are served as downloads only, never shown in the page.
CREATE TABLE ticket_attachments (
    id         TEXT PRIMARY KEY,
    ticket_id  TEXT NOT NULL REFERENCES tickets(id) ON DELETE CASCADE,
    message_id TEXT NOT NULL REFERENCES ticket_messages(id) ON DELETE CASCADE,
    name       TEXT NOT NULL,
    size       INTEGER NOT NULL,
    data       BLOB NOT NULL
) STRICT;
CREATE INDEX ticket_attachments_message ON ticket_attachments(message_id);

-- Canned replies of the answering side.
CREATE TABLE ticket_canned (
    id         TEXT PRIMARY KEY,
    owner_id   TEXT NOT NULL DEFAULT '',
    title      TEXT NOT NULL,
    body       TEXT NOT NULL,
    position   INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE INDEX ticket_canned_owner ON ticket_canned(owner_id, position);
