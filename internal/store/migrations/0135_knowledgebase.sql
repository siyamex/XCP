-- The knowledgebase (ADR-0226): articles of the side that answers tickets, the admins (owner '') or a reseller.
CREATE TABLE kb_articles (
    id         TEXT PRIMARY KEY,
    owner_id   TEXT NOT NULL DEFAULT '',
    category   TEXT NOT NULL DEFAULT '',
    title      TEXT NOT NULL,
    body       TEXT NOT NULL,           -- plain text; blank lines between paragraphs
    published  INTEGER NOT NULL DEFAULT 1,
    public     INTEGER NOT NULL DEFAULT 0, -- also shown on the store page to anyone (the admins' only)
    position   INTEGER NOT NULL DEFAULT 0,
    views      INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
) STRICT;
CREATE INDEX kb_articles_owner ON kb_articles (owner_id, category, position);
